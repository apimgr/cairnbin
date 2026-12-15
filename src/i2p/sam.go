package i2p

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	samHelloTimeout     = 10 * time.Second
	samCommandTimeout   = 10 * time.Second
	samBootstrapTimeout = 300 * time.Second
	samVersionMin       = "3.1"
	samVersionMax       = "3.3"
	i2pSignatureType    = 7
	i2pInboundLength    = 3
	i2pOutboundLength   = 3
	i2pInboundQuantity  = 5
	i2pOutboundQuantity = 5
)

var i2pBase64 = base64.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-~")

type samReply struct {
	topic, action string
	values        map[string]string
}

func parseSAMReply(line string) samReply {
	fields := strings.Fields(strings.TrimSpace(line))
	reply := samReply{values: make(map[string]string)}
	if len(fields) > 0 {
		reply.topic = fields[0]
	}
	if len(fields) > 1 {
		reply.action = fields[1]
	}
	for _, field := range fields[2:] {
		key, value, ok := strings.Cut(field, "=")
		if ok {
			reply.values[key] = strings.Trim(value, `"`)
		}
	}
	return reply
}

func samDial(ctx context.Context, address string) (net.Conn, *bufio.Reader, error) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, nil, err
	}
	reader := bufio.NewReader(conn)
	reply, err := samCommand(conn, reader, samHelloTimeout, "HELLO VERSION MIN=%s MAX=%s", samVersionMin, samVersionMax)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	if reply.topic != "HELLO" || reply.action != "REPLY" || reply.values["RESULT"] != "OK" {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("SAM HELLO failed (result %s)", safeSAMResult(reply))
	}
	return conn, reader, nil
}

func samCommand(conn net.Conn, reader *bufio.Reader, timeout time.Duration, format string, args ...any) (samReply, error) {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return samReply{}, fmt.Errorf("SAM deadline: %w", err)
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }()
	if _, err := fmt.Fprintf(conn, format+"\n", args...); err != nil {
		return samReply{}, fmt.Errorf("SAM write: %w", err)
	}
	line, err := reader.ReadString('\n')
	if err != nil {
		return samReply{}, fmt.Errorf("SAM read: %w", err)
	}
	return parseSAMReply(line), nil
}

func safeSAMResult(reply samReply) string {
	if result := reply.values["RESULT"]; result != "" {
		return result
	}
	return "invalid reply"
}

func samReachable(ctx context.Context, address string) bool {
	if strings.TrimSpace(address) == "" {
		return false
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return false
	}
	reader := bufio.NewReader(conn)
	reply, err := samCommand(conn, reader, 5*time.Second, "HELLO VERSION MIN=%s MAX=%s", samVersionMin, samVersionMax)
	if err != nil || reply.topic != "HELLO" || reply.action != "REPLY" || reply.values["RESULT"] != "OK" {
		_ = conn.Close()
		return false
	}
	_, _ = fmt.Fprintln(conn, "QUIT")
	_ = conn.Close()
	return true
}

func destinationBytes(priv string) ([]byte, error) {
	if strings.ContainsAny(priv, "\r\n\t ") {
		return nil, fmt.Errorf("invalid I2P destination key")
	}
	raw, err := i2pBase64.DecodeString(priv)
	if err != nil || len(raw) < 387 {
		return nil, fmt.Errorf("invalid I2P destination key")
	}
	destinationLength := 387 + int(binary.BigEndian.Uint16(raw[385:387]))
	if len(raw) < destinationLength {
		return nil, fmt.Errorf("truncated I2P destination key")
	}
	return raw[:destinationLength], nil
}

func b32Address(destination []byte) string {
	digest := sha256.Sum256(destination)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:])) + ".b32.i2p"
}

func loadOrCreateDestination(conn net.Conn, reader *bufio.Reader, path string, signatureType int) (string, error) {
	info, err := os.Lstat(path)
	if err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return "", fmt.Errorf("invalid persisted I2P destination key at %s", path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read persisted I2P destination key at %s: %w", path, err)
	}
	contents, err := os.ReadFile(path)
	if err == nil {
		priv := string(contents)
		if strings.ContainsAny(priv, "\r\n\t ") {
			return "", fmt.Errorf("invalid persisted I2P destination key at %s", path)
		}
		if _, err := destinationBytes(priv); err != nil {
			return "", fmt.Errorf("invalid persisted I2P destination key at %s", path)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return "", fmt.Errorf("secure persisted I2P destination key at %s: %w", path, err)
		}
		return priv, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read persisted I2P destination key at %s: %w", path, err)
	}
	reply, err := samCommand(conn, reader, samCommandTimeout, "DEST GENERATE SIGNATURE_TYPE=%d", positiveOr(signatureType, i2pSignatureType))
	if err != nil {
		return "", fmt.Errorf("DEST GENERATE: %w", err)
	}
	priv := reply.values["PRIV"]
	if reply.topic != "DEST" || reply.action != "REPLY" || reply.values["RESULT"] != "OK" || priv == "" {
		return "", fmt.Errorf("DEST GENERATE failed (result %s)", safeSAMResult(reply))
	}
	if _, err := destinationBytes(priv); err != nil {
		return "", fmt.Errorf("DEST GENERATE returned an invalid key")
	}
	if err := writeI2PKeyAtomic(path, []byte(priv)); err != nil {
		return "", fmt.Errorf("persist I2P destination key at %s: %w", path, err)
	}
	return priv, nil
}

func writeI2PKeyAtomic(path string, contents []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".site-keys-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(contents); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	if err := os.Chown(path, os.Getuid(), os.Getgid()); err != nil && runtime.GOOS != "windows" {
		return err
	}
	return nil
}

func startSAMSession(ctx context.Context, address, keyPath string, cfg Config, backendPort int, setState func(any), setAddress func(string)) (net.Conn, net.Conn, string, error) {
	control, controlReader, err := samDial(ctx, address)
	if err != nil {
		return nil, nil, "", fmt.Errorf("connect to SAM provider: %w", err)
	}
	closeControl := true
	defer func() {
		if closeControl {
			_ = control.Close()
		}
	}()
	stopCancel := context.AfterFunc(ctx, func() { _ = control.Close() })
	defer stopCancel()
	priv, err := loadOrCreateDestination(control, controlReader, keyPath, cfg.SignatureType)
	if err != nil {
		return nil, nil, "", err
	}
	destination, err := destinationBytes(priv)
	if err != nil {
		return nil, nil, "", fmt.Errorf("invalid I2P destination key")
	}
	derivedAddress := b32Address(destination)
	if setAddress != nil {
		setAddress(derivedAddress)
	}
	setState("building")
	id := fmt.Sprintf("site-%d", os.Getpid())
	bootstrapTimeout := cfg.BootstrapTimeout
	if bootstrapTimeout <= 0 {
		bootstrapTimeout = samBootstrapTimeout
	}
	var session samReply
	for attempt := 0; attempt < 2; attempt++ {
		session, err = samCommand(control, controlReader, bootstrapTimeout,
			"SESSION CREATE STYLE=STREAM ID=%s DESTINATION=%s i2cp.leaseSetEncType=4 inbound.length=%d outbound.length=%d inbound.quantity=%d outbound.quantity=%d",
			id, priv, positiveOr(cfg.InboundLength, i2pInboundLength), positiveOr(cfg.OutboundLength, i2pOutboundLength), positiveOr(cfg.InboundQuantity, i2pInboundQuantity), positiveOr(cfg.OutboundQuantity, i2pOutboundQuantity))
		if err == nil && session.values["RESULT"] == "DUPLICATED_ID" && attempt == 0 {
			id = fmt.Sprintf("%s-%d", id, time.Now().UnixNano())
			continue
		}
		break
	}
	if err != nil {
		return nil, nil, "", fmt.Errorf("SESSION CREATE: %w", err)
	}
	if session.topic != "SESSION" || session.action != "STATUS" || session.values["RESULT"] != "OK" {
		return nil, nil, "", fmt.Errorf("SESSION CREATE failed (result %s)", safeSAMResult(session))
	}
	forward, forwardReader, err := samDial(ctx, address)
	if err != nil {
		return nil, nil, "", fmt.Errorf("open SAM forwarding socket: %w", err)
	}
	stopForwardCancel := context.AfterFunc(ctx, func() { _ = forward.Close() })
	defer stopForwardCancel()
	closeForward := true
	defer func() {
		if closeForward {
			_ = forward.Close()
		}
	}()
	reply, err := samCommand(forward, forwardReader, samCommandTimeout,
		"STREAM FORWARD ID=%s PORT=%d HOST=127.0.0.1 SILENT=true", id, backendPort)
	if err != nil {
		return nil, nil, "", fmt.Errorf("STREAM FORWARD: %w", err)
	}
	if reply.topic != "STREAM" || reply.action != "STATUS" || reply.values["RESULT"] != "OK" {
		return nil, nil, "", fmt.Errorf("STREAM FORWARD failed (result %s)", safeSAMResult(reply))
	}
	closeControl = false
	closeForward = false
	return control, forward, derivedAddress, nil
}

func positiveOr(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}
