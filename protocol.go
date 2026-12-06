// SPDX-License-Identifier: MIT
package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	maxConfigBytes      = 256 * 1024
	maxSDPBytes         = 128 * 1024
	maxPacketBytes      = 4 * 1024 * 1024
	maxAudioBytes       = 64 * 1024
	mediaHeaderBytes    = 24
	videoMessageBytes   = 16 * 1024
	fragmentHeaderBytes = 8
	keyframeInterval    = 250 * time.Millisecond
)

type config struct {
	SDP      string
	PublicIP string
	MinPort  int
	MaxPort  int
}

func readConfig(r *bufio.Reader) (config, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxConfigBytes {
			return config{}, errors.New("configuration exceeds limit")
		}
		line = append(line, part...)
		if err == nil {
			break
		}
		if err != bufio.ErrBufferFull {
			return config{}, errors.New("configuration must end with newline")
		}
	}
	var c config
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return c, errors.New("invalid configuration JSON")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return c, errors.New("multiple configuration values")
	}
	if err := c.validate(); err != nil {
		return c, err
	}
	return c, nil
}

func (c config) validate() error {
	if len(c.SDP) > maxSDPBytes || !strings.HasPrefix(c.SDP, "v=0") {
		return errors.New("invalid offer SDP")
	}
	if c.MinPort < 1024 || c.MaxPort > 65535 || c.MaxPort < c.MinPort {
		return errors.New("invalid UDP port range")
	}
	if c.PublicIP != "" {
		ip := net.ParseIP(c.PublicIP)
		if ip == nil || ip.To4() == nil || !ip.IsGlobalUnicast() || ip.IsLoopback() {
			return errors.New("publicIp must be a unicast IPv4 address")
		}
	}
	return nil
}

// 此处只转发 SDM1，编解码、采样和时间戳由 Node 和浏览器解释。分配内存前检查包长，保留原包头。
func readPacket(r io.Reader) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n <= mediaHeaderBytes || n > maxPacketBytes {
		return nil, errors.New("invalid SDM1 length")
	}
	packet := make([]byte, n)
	if _, err := io.ReadFull(r, packet); err != nil {
		return nil, err
	}
	if string(packet[:4]) != "SDM1" || (packet[4] != 1 && packet[4] != 2) {
		return nil, errors.New("invalid SDM1 header")
	}
	if packet[4] == 2 && len(packet) > maxAudioBytes {
		return nil, errors.New("audio exceeds SCTP message limit")
	}
	return packet, nil
}

func fragments(packet []byte, send func([]byte) error) error {
	for offset := 0; offset < len(packet); {
		end := min(offset+videoMessageBytes-fragmentHeaderBytes, len(packet))
		fragment := make([]byte, fragmentHeaderBytes+end-offset)
		binary.BigEndian.PutUint32(fragment, uint32(len(packet)))
		binary.BigEndian.PutUint32(fragment[4:], uint32(offset))
		copy(fragment[fragmentHeaderBytes:], packet[offset:end])
		if err := send(fragment); err != nil {
			return fmt.Errorf("video DataChannel send failed: %w", err)
		}
		offset = end
	}
	return nil
}

type statusWriter struct {
	mu      sync.Mutex
	encoder *json.Encoder
	lastKey time.Time
}

func newStatusWriter(w io.Writer) *statusWriter { return &statusWriter{encoder: json.NewEncoder(w)} }
func (w *statusWriter) send(value map[string]any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.encoder.Encode(value)
}
func (w *statusWriter) requestKey() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	if !w.lastKey.IsZero() && now.Sub(w.lastKey) < keyframeInterval {
		return nil
	}
	w.lastKey = now
	return w.encoder.Encode(map[string]any{"type": "keyframe"})
}
