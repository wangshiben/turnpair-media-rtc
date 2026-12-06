// SPDX-License-Identifier: MIT
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

func freePort(t *testing.T) int {
	t.Helper()
	s, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if e != nil {
		t.Fatal(e)
	}
	p := s.LocalAddr().(*net.UDPAddr).Port
	s.Close()
	return p
}
func TestBindUsesOnlyConfiguredPort(t *testing.T) {
	port := freePort(t)
	c := config{MinPort: port, MaxPort: port}
	first, err := bindUDP(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bindUDP(c); err == nil {
		first.Close()
		t.Fatal("bound outside range or stole socket")
	}
	first.Close()
	again, err := bindUDP(c)
	if err != nil {
		t.Fatal("port not reusable", err)
	}
	again.Close()
}
func TestRealDataChannelsFramingAndEOFRelease(t *testing.T) {
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	browser, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	video, err := browser.CreateDataChannel("sdm-video", nil)
	if err != nil {
		t.Fatal(err)
	}
	life := uint16(120)
	unordered := false
	audio, err := browser.CreateDataChannel("sdm-audio", &webrtc.DataChannelInit{Ordered: &unordered, MaxPacketLifeTime: &life})
	if err != nil {
		t.Fatal(err)
	}
	videoPackets := make(chan []byte, 2)
	audioPackets := make(chan []byte, 1)
	var assembly []byte
	video.OnMessage(func(m webrtc.DataChannelMessage) {
		if len(m.Data) < 8 || len(m.Data) > 16384 {
			t.Error("invalid video message")
			return
		}
		total, offset := int(binary.BigEndian.Uint32(m.Data)), int(binary.BigEndian.Uint32(m.Data[4:]))
		if offset == 0 {
			assembly = make([]byte, 0, total)
		}
		if offset != len(assembly) {
			t.Error("nonconsecutive fragments")
			return
		}
		assembly = append(assembly, m.Data[8:]...)
		if len(assembly) == total {
			videoPackets <- assembly
			assembly = nil
		}
	})
	audio.OnMessage(func(m webrtc.DataChannelMessage) { audioPackets <- m.Data })
	offer, err := browser.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(browser)
	if err = browser.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(5 * time.Second):
		t.Fatal("client gathering timeout")
	}
	input, inputWriter := io.Pipe()
	defer inputWriter.Close()
	output, outputWriter := io.Pipe()
	defer output.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, input, outputWriter); outputWriter.Close() }()
	port := freePort(t)
	configBytes, _ := json.Marshal(map[string]any{"sdp": browser.LocalDescription().SDP, "minPort": port, "maxPort": port})
	go func() { _, _ = inputWriter.Write(append(configBytes, '\n')) }()
	events := make(chan map[string]any, 8)
	go func() {
		s := bufio.NewScanner(output)
		s.Buffer(make([]byte, 4096), maxConfigBytes)
		for s.Scan() {
			var e map[string]any
			if json.Unmarshal(s.Bytes(), &e) == nil {
				events <- e
			}
		}
		close(events)
	}()
	ready := false
	for !ready {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("helper stopped before ready")
			}
			switch event["type"] {
			case "answer":
				sdp := event["sdp"].(string)
				candidates := 0
				for _, line := range strings.Split(sdp, "\n") {
					if !strings.HasPrefix(line, "a=candidate:") {
						continue
					}
					fields := strings.Fields(line)
					if len(fields) < 8 || fields[2] != "udp" || fields[5] != strconv.Itoa(port) || net.ParseIP(fields[4]).To4() == nil {
						t.Fatal("candidate outside UDP4 port policy")
					}
					candidates++
				}
				if candidates == 0 {
					t.Fatal("no UDP4 candidates")
				}
				if strings.Contains(sdp, " tcp ") {
					t.Fatal("TCP ICE candidate")
				}
				if err := browser.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
					t.Fatal(err)
				}
			case "ready":
				ready = true
			}
		case err := <-done:
			t.Fatal("helper exited", err)
		case <-ctx.Done():
			t.Fatal("RTC handshake timeout")
		}
	}
	wantVideo := packet(1, true, 100000)
	wantAudio := packet(2, false, 19224)
	go func() { _, _ = inputWriter.Write(append(framed(wantVideo), framed(wantAudio)...)) }()
	select {
	case got := <-videoPackets:
		if !bytes.Equal(got, wantVideo) {
			t.Fatal("video bytes changed")
		}
	case <-ctx.Done():
		t.Fatal("video timeout")
	}
	select {
	case got := <-audioPackets:
		if !bytes.Equal(got, wantAudio) {
			t.Fatal("audio bytes changed")
		}
	case <-ctx.Done():
		t.Fatal("audio timeout")
	}
	inputWriter.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("EOF was not clean", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("helper did not exit on EOF")
	}
	s, err := bindUDP(config{MinPort: port, MaxPort: port})
	if err != nil {
		t.Fatal("UDP port leaked", err)
	}
	s.Close()
}

func TestCancellationBeforeConfigDoesNotHang(t *testing.T) {
	input, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, input, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation blocked waiting for initial JSON")
	}
}
