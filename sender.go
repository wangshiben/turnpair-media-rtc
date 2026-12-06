// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"sync"
)

const (
	videoHighWater   = 256 * 1024
	audioHighWater   = 64 * 1024
	videoQueueFrames = 2
)

type dataSender interface {
	Send([]byte) error
	BufferedAmount() uint64
}

// 最多排队两帧未发送的视频。溢出时按整帧丢弃，等待新关键帧重建 H.264 参考链，避免拼接不同帧的分片。
type videoQueue struct {
	mu         sync.Mutex
	frames     [][]byte
	waitingKey bool
	changed    chan struct{}
}

func newVideoQueue() *videoQueue {
	return &videoQueue{waitingKey: true, changed: make(chan struct{}, 1)}
}
func (q *videoQueue) offer(packet []byte) (requestKey bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.frames) >= videoQueueFrames {
		q.frames = nil
		q.waitingKey = true
		requestKey = true
	}
	key := packet[5]&1 != 0
	if q.waitingKey && !key {
		return true
	}
	if key {
		q.waitingKey = false
	}
	q.frames = append(q.frames, packet)
	select {
	case q.changed <- struct{}{}:
	default:
	}
	return requestKey
}
func (q *videoQueue) reset() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.frames = nil
	q.waitingKey = true
}
func (q *videoQueue) take(ctx context.Context) ([]byte, bool) {
	for {
		q.mu.Lock()
		if len(q.frames) > 0 {
			packet := q.frames[0]
			q.frames[0] = nil
			q.frames = q.frames[1:]
			q.mu.Unlock()
			return packet, true
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, false
		case <-q.changed:
		}
	}
}
func sendVideo(ctx context.Context, q *videoQueue, dc dataSender, status *statusWriter) error {
	for {
		packet, ok := q.take(ctx)
		if !ok {
			return nil
		}
		// 在第一个分片前检查背压，已接收的帧须连续发送完整。单帧最大 4 MiB，可能暂时超过缓冲软上限。
		if dc.BufferedAmount() > videoHighWater {
			q.reset()
			if err := status.requestKey(); err != nil {
				return err
			}
			continue
		}
		if err := fragments(packet, dc.Send); err != nil {
			return err
		}
	}
}
func offerAudio(queue chan []byte, packet []byte) {
	select {
	case queue <- packet:
		return
	default:
	}
	select {
	case <-queue:
	default:
	}
	select {
	case queue <- packet:
	default:
	}
}
func sendAudio(ctx context.Context, queue <-chan []byte, dc dataSender) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case packet := <-queue:
			// 音频单独调度，过期样本不会阻塞标准输入或视频发送。
			if dc.BufferedAmount() > audioHighWater {
				continue
			}
			if err := dc.Send(packet); err != nil {
				return err
			}
		}
	}
}
