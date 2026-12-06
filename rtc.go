// SPDX-License-Identifier: MIT
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

const connectionTimeout = 25 * time.Second

func bindUDP(c config) (*net.UDPConn, error) {
	for port := c.MinPort; port <= c.MaxPort; port++ {
		socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
		if err == nil {
			return socket, nil
		}
	}
	return nil, errors.New("no available UDP port in configured range")
}

// 每个进程及其视频租约独占一个 UDP 套接字。无需 TCP ICE、STUN/TURN、编解码器、HTTP 服务或常驻监听端口。
func createPeer(c config) (*webrtc.PeerConnection, io.Closer, error) {
	socket, err := bindUDP(c)
	if err != nil {
		return nil, nil, err
	}
	mux := ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: socket})
	settings := webrtc.SettingEngine{}
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetICEUDPMux(mux)
	settings.SetICETimeouts(5*time.Second, 8*time.Second, 2*time.Second)
	settings.SetSCTPMaxMessageSize(maxAudioBytes)
	settings.SetSCTPMaxReceiveBufferSize(maxAudioBytes)
	if c.PublicIP != "" {
		settings.SetNAT1To1IPs([]string{c.PublicIP}, webrtc.ICECandidateTypeHost)
	}
	pc, err := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		mux.Close()
		return nil, nil, err
	}
	return pc, mux, nil
}

func run(parent context.Context, input io.Reader, output io.Writer) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if closer, ok := input.(io.ReadCloser); ok {
		defer closer.Close()
	}
	reader := bufio.NewReaderSize(input, 64*1024)
	type configResult struct {
		value config
		err   error
	}
	configured := make(chan configResult, 1)
	go func() { value, err := readConfig(reader); configured <- configResult{value, err} }()
	configTimer := time.NewTimer(10 * time.Second)
	defer configTimer.Stop()
	var c config
	select {
	case result := <-configured:
		if result.err != nil {
			return result.err
		}
		c = result.value
	case <-ctx.Done():
		return nil
	case <-configTimer.C:
		return errors.New("configuration timed out")
	}
	configTimer.Stop()
	status := newStatusWriter(output)
	pc, mux, err := createPeer(c)
	if err != nil {
		return err
	}
	failures := make(chan error, 1)
	fail := func(err error) {
		select {
		case failures <- err:
		default:
		}
		cancel()
	}
	ready := make(chan struct{})
	var channelsMu sync.Mutex
	channels := map[string]*webrtc.DataChannel{}
	opened := map[string]bool{}
	var readyOnce sync.Once
	video := newVideoQueue()
	audio := make(chan []byte, 1)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		// 先关闭 SCTP 以唤醒阻塞的写入操作，再等待发送协程退出。
		_ = pc.Close()
		_ = mux.Close()
		workers.Wait()
	}()

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed {
			fail(errors.New("WebRTC connection failed"))
		}
		if state == webrtc.PeerConnectionStateClosed {
			cancel()
		}
	})
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		channelsMu.Lock()
		label := dc.Label()
		valid := channels[label] == nil
		switch label {
		case "sdm-video":
			valid = valid && dc.Ordered() && dc.MaxPacketLifeTime() == nil && dc.MaxRetransmits() == nil
		case "sdm-audio":
			valid = valid && !dc.Ordered() && dc.MaxPacketLifeTime() != nil && *dc.MaxPacketLifeTime() > 0 && dc.MaxRetransmits() == nil
		default:
			valid = false
		}
		if !valid {
			channelsMu.Unlock()
			fail(errors.New("invalid or duplicate DataChannel"))
			return
		}
		channels[label] = dc
		channelsMu.Unlock()
		dc.OnClose(func() { fail(errors.New("DataChannel closed")) })
		dc.OnError(func(error) { fail(errors.New("DataChannel failed")) })
		dc.OnOpen(func() {
			channelsMu.Lock()
			opened[label] = true
			both := opened["sdm-video"] && opened["sdm-audio"]
			channelsMu.Unlock()
			if both {
				readyOnce.Do(func() {
					if err := status.send(map[string]any{"type": "ready"}); err != nil {
						fail(err)
						return
					}
					close(ready)
				})
			}
		})
	})
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: c.SDP}); err != nil {
		return errors.New("cannot accept offer SDP")
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return errors.New("cannot create answer SDP")
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return errors.New("cannot set answer SDP")
	}
	timer := time.NewTimer(connectionTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return parentOrFailure(parent, failures)
	case <-timer.C:
		return errors.New("ICE gathering timed out")
	case <-gathered:
	}
	if err := status.send(map[string]any{"type": "answer", "sdp": pc.LocalDescription().SDP}); err != nil {
		return err
	}

	// 继续使用读取 JSON 行的同一个缓冲读取器，父进程可能已将后续二进制数据一并写入。读到 EOF 时立即取消。
	go func() {
		for {
			packet, err := readPacket(reader)
			if err != nil {
				if err == io.EOF {
					cancel()
				} else {
					fail(errors.New("truncated or invalid framed SDM1 input"))
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			default:
			}
			if packet[4] == 1 {
				if video.offer(packet) {
					if err := status.requestKey(); err != nil {
						fail(err)
						return
					}
				}
			} else {
				offerAudio(audio, packet)
			}
		}
	}()
	select {
	case <-ctx.Done():
		return parentOrFailure(parent, failures)
	case <-timer.C:
		return errors.New("DataChannels did not open before deadline")
	case <-ready:
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	channelsMu.Lock()
	v, a := channels["sdm-video"], channels["sdm-audio"]
	channelsMu.Unlock()
	for _, send := range []func() error{
		func() error { return sendVideo(ctx, video, v, status) },
		func() error { return sendAudio(ctx, audio, a) },
	} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := send(); err != nil {
				fail(fmt.Errorf("media send: %w", err))
			}
		}()
	}
	<-ctx.Done()
	return parentOrFailure(parent, failures)
}

func parentOrFailure(parent context.Context, failures <-chan error) error {
	if parent.Err() != nil {
		return nil
	}
	select {
	case err := <-failures:
		return err
	default:
		return nil
	}
}
