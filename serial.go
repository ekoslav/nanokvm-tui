package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

func findUSBSerialDevice() string {
	if _, err := os.Stat("/dev/ttyGS0"); err == nil {
		return "/dev/ttyGS0"
	}
	matches, _ := filepath.Glob("/dev/ttyGS*")
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}

func configureSerialPort(fd int) error {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlTCGETS, uintptr(unsafe.Pointer(&t)))
	if errno != 0 {
		return errno
	}
	t.Iflag = 0
	t.Oflag = 0
	t.Lflag = 0
	t.Cflag = syscall.CS8 | syscall.CREAD | syscall.CLOCAL | syscall.B115200
	t.Ispeed = syscall.B115200
	t.Ospeed = syscall.B115200
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlTCSETS, uintptr(unsafe.Pointer(&t)))
	if errno != 0 {
		return errno
	}
	return nil
}

// RunSerialConsole attaches stdin/stdout to the NanoKVM USB serial gadget (/dev/ttyGS0)
// in raw 115200 8N1 mode until the user presses Ctrl-] (0x1d).
func RunSerialConsole(logger *AuditLogger) string {
	dev := findUSBSerialDevice()
	if dev == "" {
		return "Serial console unavailable: /dev/ttyGS0 not found (enable USB Serial in NanoKVM)"
	}

	f, err := os.OpenFile(dev, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return fmt.Sprintf("Failed to open %s: %v", dev, err)
	}
	defer f.Close()

	if err := configureSerialPort(int(f.Fd())); err != nil {
		return fmt.Sprintf("Failed to configure %s: %v", dev, err)
	}
	_ = exec.Command("stty", "-F", dev, "115200", "raw", "-echo", "-echoe", "-echok").Run()

	raw, err := EnterRawMode()
	if err != nil {
		return fmt.Sprintf("Failed to enter raw mode: %v", err)
	}
	defer raw.Restore()

	logger.LogAction(dev, "serial_console_attach", 0, false, "115200 8N1")
	fmt.Printf("\r\n--- Connected to %s (115200 8N1). Press Ctrl-] to return to nanokvm ---\r\n", dev)

	done := make(chan struct{})
	// Serial -> stdout
	go func() {
		buf := make([]byte, 1024)
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				_, _ = os.Stdout.Write(buf[:n])
			}
			if rerr != nil {
				select {
				case <-done:
				default:
					close(done)
				}
				return
			}
		}
	}()

	// Stdin -> serial (watch for Ctrl-] = 0x1d)
	// Use syscall.Read directly because Go's os.File.Read converts n==0 (from VMIN=0, VTIME=1) into io.EOF.
	stdinFd := int(os.Stdin.Fd())
	buf := make([]byte, 256)
	for {
		select {
		case <-done:
			fmt.Printf("\r\n--- Disconnected from %s ---\r\n", dev)
			return "Serial console disconnected"
		default:
		}
		n, rerr := syscall.Read(stdinFd, buf)
		if rerr == syscall.EINTR || rerr == syscall.EAGAIN {
			continue
		}
		if rerr != nil {
			break
		}
		if n == 0 {
			continue
		}
		detach := false
		for i := 0; i < n; i++ {
			if buf[i] == 0x1d { // Ctrl-]
				detach = true
				if i > 0 {
					_, _ = f.Write(buf[:i])
				}
				break
			}
		}
		if detach {
			break
		}
		_, _ = f.Write(buf[:n])
	}

	fmt.Printf("\r\n--- Detached from %s ---\r\n", dev)
	logger.LogAction(dev, "serial_console_detach", 0, false, "ok")
	return "Detached from " + dev
}
