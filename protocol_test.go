// SPDX-License-Identifier: MIT
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func packet(kind byte, key bool, size int) []byte {
	p := make([]byte, size)
	copy(p, "SDM1")
	p[4] = kind
	if key {
		p[5] = 1
	}
	binary.BigEndian.PutUint16(p[6:], 1280)
	binary.BigEndian.PutUint16(p[8:], 720)
	for i := mediaHeaderBytes; i < len(p); i++ {
		p[i] = byte(i * 37)
	}
	return p
}
func framed(p []byte) []byte {
	result := make([]byte, len(p)+4)
	binary.BigEndian.PutUint32(result, uint32(len(p)))
	copy(result[4:], p)
	return result
}
func TestConfigAndCoalescedFraming(t *testing.T) {
	line := []byte("{\"sdp\":\"v=0\\r\\n\",\"publicIp\":\"203.0.113.10\",\"minPort\":4100,\"maxPort\":4101}\n")
	want := packet(1, true, 65536)
	r := bufio.NewReader(bytes.NewReader(append(line, framed(want)...)))
	c, err := readConfig(r)
	if err != nil || c.PublicIP != "203.0.113.10" {
		t.Fatalf("config: %+v %v", c, err)
	}
	got, err := readPacket(r)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("coalesced first frame lost", err)
	}
	if _, err = readPacket(r); err != io.EOF {
		t.Fatal("expected clean EOF", err)
	}
}
func TestRejectInvalidConfig(t *testing.T) {
	for _, line := range []string{
		"{}\n", "{\"sdp\":\"v=0\",\"minPort\":0,\"maxPort\":65535}\n",
		"{\"sdp\":\"v=0\",\"minPort\":4200,\"maxPort\":4100}\n",
		"{\"sdp\":\"v=0\",\"minPort\":4100,\"maxPort\":65536}\n",
		"{\"sdp\":\"v=0\",\"minPort\":4100,\"maxPort\":4101,\"publicIp\":\"::1\"}\n",
		"{\"sdp\":\"v=0\",\"minPort\":4100,\"maxPort\":4101,\"publicIp\":\"0.0.0.0\"}\n",
		"{\"sdp\":\"v=0\",\"minPort\":4100,\"maxPort\":4101,\"publicIp\":\"example.com\"}\n",
		"{\"sdp\":\"v=0\",\"minPort\":4100,\"maxPort\":4101,\"stun\":\"unsafe\"}\n",
		"{\"sdp\":\"v=0\",\"minPort\":4100,\"maxPort\":4101} {}\n",
		strings.Repeat("x", maxConfigBytes+1) + "\n", "{}",
	} {
		if _, err := readConfig(bufio.NewReader(strings.NewReader(line))); err == nil {
			t.Fatalf("accepted bad config (length %d)", len(line))
		}
	}
}
func TestSDM1BoundsAndTruncation(t *testing.T) {
	for _, p := range [][]byte{{}, packet(3, false, 25), packet(2, false, maxAudioBytes+1)} {
		if _, err := readPacket(bytes.NewReader(framed(p))); err == nil {
			t.Fatalf("accepted invalid packet size %d", len(p))
		}
	}
	huge := []byte{255, 255, 255, 255}
	if _, err := readPacket(bytes.NewReader(huge)); err == nil {
		t.Fatal("oversize allocation allowed")
	}
	for _, p := range [][]byte{{0, 0}, append([]byte{0, 0, 1, 0}, []byte("SDM1")...)} {
		if _, err := readPacket(bytes.NewReader(p)); err == nil {
			t.Fatal("accepted truncated frame")
		}
	}
	want := packet(2, false, 19224)
	got, err := readPacket(bytes.NewReader(framed(want)))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal(err)
	}
}
func TestVideoFragmentRoundTrip(t *testing.T) {
	for _, size := range []int{25, 16376, 16377, 65536, maxPacketBytes} {
		want := packet(1, true, size)
		var got []byte
		calls := 0
		err := fragments(want, func(f []byte) error {
			if len(f) > 16384 || int(binary.BigEndian.Uint32(f)) != size || int(binary.BigEndian.Uint32(f[4:])) != len(got) {
				t.Fatal("invalid fragment header")
			}
			got = append(got, f[8:]...)
			calls++
			return nil
		})
		if err != nil || !bytes.Equal(got, want) || calls < 1 {
			t.Fatal("reassembly failed", size, err)
		}
	}
	err := fragments(packet(1, true, 65536), func([]byte) error { return errors.New("closed") })
	if err == nil {
		t.Fatal("send error swallowed")
	}
}
func TestVideoQueueOverflowAndReferenceRecovery(t *testing.T) {
	q := newVideoQueue()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !q.offer(packet(1, false, 25)) {
		t.Fatal("initial delta accepted")
	}
	key := packet(1, true, 26)
	if q.offer(key) {
		t.Fatal("initial key rejected")
	}
	q.offer(packet(1, false, 27))
	if !q.offer(packet(1, false, 28)) {
		t.Fatal("overflow did not request key")
	}
	if len(q.frames) != 0 || !q.waitingKey {
		t.Fatal("stale chain retained")
	}
	if !q.offer(packet(1, false, 29)) {
		t.Fatal("delta accepted before recovery")
	}
	key = packet(1, true, 30)
	q.offer(key)
	got, ok := q.take(ctx)
	if !ok || !bytes.Equal(got, key) {
		t.Fatal("new key lost")
	}
	q.reset()
	cancel()
	if _, ok = q.take(ctx); ok {
		t.Fatal("cancel did not stop reader")
	}
}

type fakeSender struct {
	buffer uint64
	send   func([]byte) error
}

func (s *fakeSender) BufferedAmount() uint64 { return s.buffer }
func (s *fakeSender) Send(p []byte) error {
	if s.send != nil {
		return s.send(p)
	}
	return nil
}
func TestBackpressureDropsWholeFrames(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	q := newVideoQueue()
	q.offer(packet(1, true, 100000))
	var log bytes.Buffer
	dc := &fakeSender{buffer: videoHighWater + 1, send: func([]byte) error { t.Error("sent while congested"); return nil }}
	done := make(chan error, 1)
	go func() { done <- sendVideo(ctx, q, dc, newStatusWriter(&log)) }()
	// 通过队列状态判断进度，避免与写入协程同时读取 bytes.Buffer。
	deadline := time.Now().Add(time.Second)
	for {
		q.mu.Lock()
		waiting := q.waitingKey
		q.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sender did not react")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "keyframe") {
		t.Fatal("missing key request")
	}
}
func TestKeyframeStatusRateLimitAndConcurrency(t *testing.T) {
	var output bytes.Buffer
	w := newStatusWriter(&output)
	var group sync.WaitGroup
	for i := 0; i < 100; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := w.requestKey(); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	scanner := bufio.NewScanner(&output)
	count := 0
	for scanner.Scan() {
		var v map[string]any
		if json.Unmarshal(scanner.Bytes(), &v) != nil || v["type"] != "keyframe" {
			t.Fatal("interleaved status")
		}
		count++
	}
	if count != 1 {
		t.Fatalf("not rate limited: %d", count)
	}
}
func TestAudioLatestPacketAndWholeMessage(t *testing.T) {
	queue := make(chan []byte, 1)
	a, b := packet(2, false, 28), packet(2, false, 32)
	offerAudio(queue, a)
	offerAudio(queue, b)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dc := &fakeSender{send: func(p []byte) error {
		if !bytes.Equal(p, b) {
			t.Error("stale or wrapped audio")
		}
		cancel()
		return nil
	}}
	if err := sendAudio(ctx, queue, dc); err != nil {
		t.Fatal(err)
	}
}
