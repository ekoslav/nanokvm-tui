package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

var ErrUnauthorized = errors.New("unauthorized")

type GPIOState struct {
	Known     bool
	Pwr       bool
	HDD       bool
	UpdatedAt time.Time
}

type APIClient struct {
	baseURL    string
	insecure   bool
	httpClient *http.Client
	sseClient  *http.Client
	token      string

	mu       sync.RWMutex
	authed   bool
	lastErr  string
	atxState string
}

func NewAPIClient(baseURL, token string, insecure bool) (*APIClient, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	tlsCfg := &tls.Config{InsecureSkipVerify: insecure}
	tr := &http.Transport{
		TLSClientConfig:       tlsCfg,
		ResponseHeaderTimeout: 5 * time.Second,
	}
	sseTr := &http.Transport{
		TLSClientConfig:       tlsCfg,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	c := &APIClient{
		baseURL:  strings.TrimRight(baseURL, "/"),
		insecure: insecure,
		token:    token,
		httpClient: &http.Client{
			Jar:       jar,
			Transport: tr,
			Timeout:   8 * time.Second,
		},
		sseClient: &http.Client{
			Jar:       jar,
			Transport: sseTr,
		},
		atxState: "unknown",
	}
	if token != "" {
		if u, err := url.Parse(c.baseURL); err == nil {
			jar.SetCookies(u, []*http.Cookie{{
				Name:  "nano-kvm-token",
				Value: token,
				Path:  "/",
			}})
		}
		c.authed = true
	}
	return c, nil
}

func (c *APIClient) addAuth(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
}

func (c *APIClient) IsAuthed() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.authed
}

func (c *APIClient) Status() (authed bool, lastErr string, atx string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.authed, c.lastErr, c.atxState
}

func (c *APIClient) setStatus(authed bool, errStr string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.authed = authed
	c.lastErr = errStr
}

type apiEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (c *APIClient) Login(username, password string) error {
	payload := map[string]string{
		"username":         username,
		"passwordEncoding": "plain",
		"password":         password,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, c.baseURL+"/api/auth/login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-NanoKVM-Return-Token", "1")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.setStatus(false, err.Error())
		return err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		c.setStatus(false, "invalid credentials")
		return ErrUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		c.setStatus(false, msg)
		return errors.New(msg)
	}

	var env apiEnvelope
	if json.Unmarshal(raw, &env) == nil && env.Code != 0 {
		msg := env.Msg
		if msg == "" {
			msg = fmt.Sprintf("login failed (code %d)", env.Code)
		}
		c.setStatus(false, msg)
		return errors.New(msg)
	}

	var dataObj struct {
		Token string `json:"token"`
	}
	if len(env.Data) > 0 && json.Unmarshal(env.Data, &dataObj) == nil && dataObj.Token != "" {
		c.token = dataObj.Token
		if u, err := url.Parse(c.baseURL); err == nil {
			c.httpClient.Jar.SetCookies(u, []*http.Cookie{{
				Name:  "nano-kvm-token",
				Value: dataObj.Token,
				Path:  "/",
			}})
		}
	}

	c.setStatus(true, "")
	return nil
}

func (c *APIClient) Probe() (int, error) {
	req, err := http.NewRequest(http.MethodGet, c.baseURL+"/api/vm/info", nil)
	if err != nil {
		return 0, err
	}
	c.addAuth(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.setStatus(false, err.Error())
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32*1024))

	if resp.StatusCode == http.StatusUnauthorized {
		c.setStatus(false, "unauthorized (401)")
		return resp.StatusCode, ErrUnauthorized
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		c.setStatus(true, "")
		c.fetchATX()
		return resp.StatusCode, nil
	}
	c.setStatus(false, fmt.Sprintf("HTTP %d", resp.StatusCode))
	return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
}

func (c *APIClient) fetchATX() {
	req, err := http.NewRequest(http.MethodGet, c.baseURL+"/api/vm/atx", nil)
	if err != nil {
		return
	}
	c.addAuth(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	var env struct {
		Code int `json:"code"`
		Data struct {
			Enabled bool `json:"enabled"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Code == 0 {
		c.mu.Lock()
		if env.Data.Enabled {
			c.atxState = "on"
		} else {
			c.atxState = "off"
		}
		c.mu.Unlock()
	}
}

func (c *APIClient) TriggerGPIO(actionType string, durationMs int, dryRun bool) (int, error) {
	if dryRun {
		return 200, nil
	}
	code, envCode, msg, err := c.postGPIO(actionType, durationMs, "")
	if err == nil {
		return code, nil
	}
	// If another session holds input control (code -4), claim a temporary input lease via /api/ws and retry.
	if envCode == -4 {
		lease, conn, lerr := c.acquireInputLease()
		if conn != nil {
			defer func() {
				_ = writeWSFrame(conn, 0x2, []byte{3, 0})
				_ = conn.Close()
			}()
		}
		if lerr == nil && lease != "" {
			code2, _, _, err2 := c.postGPIO(actionType, durationMs, lease)
			return code2, err2
		}
		if lerr != nil {
			return code, fmt.Errorf("%s (lease claim failed: %v)", msg, lerr)
		}
	}
	return code, err
}

func (c *APIClient) postGPIO(actionType string, durationMs int, lease string) (httpCode int, envCode int, envMsg string, err error) {
	payload := map[string]any{
		"type":     actionType,
		"duration": durationMs,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, c.baseURL+"/api/vm/gpio", bytes.NewReader(body))
	if err != nil {
		return 0, 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if lease != "" {
		req.Header.Set("X-NanoKVM-Input-Lease", lease)
	}
	c.addAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))

	if resp.StatusCode == http.StatusUnauthorized {
		c.setStatus(false, "unauthorized (401)")
		return resp.StatusCode, 0, "", ErrUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, 0, "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var env apiEnvelope
	if json.Unmarshal(raw, &env) == nil && env.Code != 0 {
		return resp.StatusCode, env.Code, env.Msg, fmt.Errorf("API code %d: %s", env.Code, env.Msg)
	}
	return resp.StatusCode, 0, "", nil
}

func (c *APIClient) acquireInputLease() (string, net.Conn, error) {
	u, err := url.Parse(c.baseURL)
	if err != nil {
		return "", nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "https" {
			host += ":443"
		} else {
			host += ":80"
		}
	}
	var conn net.Conn
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if u.Scheme == "https" {
		conn, err = tls.DialWithDialer(dialer, "tcp", host, &tls.Config{InsecureSkipVerify: c.insecure})
	} else {
		conn, err = dialer.Dial("tcp", host)
	}
	if err != nil {
		return "", nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	var keyBytes [16]byte
	_, _ = rand.Read(keyBytes[:])
	wsKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	var cookieParts []string
	if c.httpClient.Jar != nil {
		for _, ck := range c.httpClient.Jar.Cookies(u) {
			cookieParts = append(cookieParts, ck.Name+"="+ck.Value)
		}
	}
	if c.token != "" && len(cookieParts) == 0 {
		cookieParts = append(cookieParts, "nano-kvm-token="+c.token)
	}

	var reqBuf bytes.Buffer
	fmt.Fprintf(&reqBuf, "GET /api/ws HTTP/1.1\r\n")
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", u.Host)
	fmt.Fprintf(&reqBuf, "Upgrade: websocket\r\n")
	fmt.Fprintf(&reqBuf, "Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuf, "Sec-WebSocket-Key: %s\r\n", wsKey)
	fmt.Fprintf(&reqBuf, "Sec-WebSocket-Version: 13\r\n")
	fmt.Fprintf(&reqBuf, "Origin: %s\r\n", c.baseURL)
	if len(cookieParts) > 0 {
		fmt.Fprintf(&reqBuf, "Cookie: %s\r\n", strings.Join(cookieParts, "; "))
	}
	if c.token != "" {
		fmt.Fprintf(&reqBuf, "Authorization: Bearer %s\r\n", c.token)
	}
	reqBuf.WriteString("\r\n")

	if _, err := conn.Write(reqBuf.Bytes()); err != nil {
		_ = conn.Close()
		return "", nil, err
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return "", nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return "", nil, fmt.Errorf("ws handshake HTTP %d", resp.StatusCode)
	}
	// Verify Sec-WebSocket-Accept just in case
	h := sha1.Sum([]byte(wsKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	expectedAccept := base64.StdEncoding.EncodeToString(h[:])
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != "" && got != expectedAccept {
		_ = conn.Close()
		return "", nil, errors.New("invalid ws accept header")
	}

	// Send Control=true ([3, 1]) to request input lease
	if err := writeWSFrame(conn, 0x2, []byte{3, 1}); err != nil {
		_ = conn.Close()
		return "", nil, err
	}

	for i := 0; i < 16; i++ {
		opcode, payload, err := readWSFrame(br)
		if err != nil {
			_ = conn.Close()
			return "", nil, err
		}
		if opcode == 0x8 { // close
			_ = conn.Close()
			return "", nil, errors.New("ws closed by server")
		}
		if opcode == 0x9 { // ping -> pong
			_ = writeWSFrame(conn, 0xA, payload)
			continue
		}
		if opcode != 0x1 {
			continue
		}
		var msg struct {
			Type string `json:"type"`
			Data string `json:"data"`
		}
		if json.Unmarshal(payload, &msg) == nil && msg.Type == "control" {
			var ctrl struct {
				Enabled bool   `json:"enabled"`
				Lease   string `json:"lease"`
			}
			if json.Unmarshal([]byte(msg.Data), &ctrl) == nil && ctrl.Enabled && ctrl.Lease != "" {
				return ctrl.Lease, conn, nil
			}
		}
	}
	_ = conn.Close()
	return "", nil, errors.New("no input lease received")
}

func writeWSFrame(w io.Writer, opcode byte, payload []byte) error {
	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0F)
	n := len(payload)
	idx := 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n)
	case n < 65536:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		idx = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		idx = 10
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	copy(hdr[idx:idx+4], mask[:])
	idx += 4

	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.Write(hdr[:idx]); err != nil {
		return err
	}
	if n > 0 {
		_, err := w.Write(masked)
		return err
	}
	return nil
}

func readWSFrame(r *bufio.Reader) (byte, []byte, error) {
	var b2 [2]byte
	if _, err := io.ReadFull(r, b2[:]); err != nil {
		return 0, nil, err
	}
	opcode := b2[0] & 0x0F
	masked := (b2[1] & 0x80) != 0
	length := uint64(b2[1] & 0x7F)
	if length == 126 {
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	} else if length == 127 {
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > 1024*1024 {
		return 0, nil, errors.New("ws frame too large")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
	}
	return opcode, payload, nil
}

// StreamGPIOEvents maintains an SSE connection to /api/vm/gpio/events and
// pushes updates onto ch until ctx is cancelled.
func (c *APIClient) StreamGPIOEvents(ctx context.Context, ch chan<- GPIOState) {
	for {
		if ctx.Err() != nil {
			return
		}
		if !c.IsAuthed() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(1 * time.Second):
				continue
			}
		}

		err := c.readSSEOnce(ctx, ch)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrUnauthorized) {
			c.setStatus(false, "unauthorized (401)")
		} else if err != nil {
			c.setStatus(c.IsAuthed(), "SSE: "+err.Error())
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (c *APIClient) readSSEOnce(ctx context.Context, ch chan<- GPIOState) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/vm/gpio/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	c.addAuth(req)

	resp, err := c.sseClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	c.setStatus(true, "")
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "null" {
			continue
		}
		var evt struct {
			Pwr *bool `json:"pwr"`
			HDD *bool `json:"hdd"`
		}
		if json.Unmarshal([]byte(payload), &evt) == nil && evt.Pwr != nil && evt.HDD != nil {
			select {
			case ch <- GPIOState{
				Known:     true,
				Pwr:       *evt.Pwr,
				HDD:       *evt.HDD,
				UpdatedAt: time.Now(),
			}:
			default:
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}
