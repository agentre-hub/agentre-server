package relay_svc

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// streamPublishFields 扫出一次 XADD 写进 stream 的字段表。
func streamPublishFields(t *testing.T, hook *commandLogHook) map[string]string {
	t.Helper()
	hook.mu.Lock()
	defer hook.mu.Unlock()
	for _, args := range hook.cmds {
		if len(args) == 0 {
			continue
		}
		if cmd, _ := args[0].(string); !strings.EqualFold(cmd, "xadd") {
			continue
		}
		fields := make(map[string]string)
		for i := 3; i+1 < len(args); i += 2 {
			key, _ := args[i].(string)
			value := args[i+1]
			switch v := value.(type) {
			case string:
				fields[key] = v
			case []byte:
				fields[key] = string(v)
			}
		}
		return fields
	}
	t.Fatal("publishAndWait 没有发出 XADD")
	return nil
}

// Given 任意字节的帧（含 0x00、0xff、非法 UTF-8、空帧与 1 MiB 大帧）；When 经 Redis
// Stream 从一副本转投到另一副本；Then 收件方拿到的字节与发出的一字不差，且写入 stream
// 的是原始字节而非 base64 文本。
func TestRedisForwarderDeliversArbitraryFrameBytesAcrossInstances(t *testing.T) {
	mini := miniredis.RunT(t)
	publisherLog := &commandLogHook{}
	clientA := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	clientB := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	clientA.AddHook(publisherLog)
	t.Cleanup(func() { require.NoError(t, clientA.Close()) })
	t.Cleanup(func() { require.NoError(t, clientB.Close()) })
	configA := Config{InstanceID: "server-a", OnlineTTL: 30 * time.Second}
	configB := Config{InstanceID: "server-b", OnlineTTL: 30 * time.Second}
	forwarderA := NewRedisForwarder(configA, clientA)
	forwarderB := NewRedisForwarder(configB, clientB)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: configB.InstanceID}

	cases := []struct {
		name  string
		frame []byte
	}{
		{"text", []byte("request")},
		{"nul-and-high-bytes", []byte{0x00, 0xff, 0xfe, 0x00, 'a'}},
		{"invalid-utf8", []byte{0xc3, 0x28, 0xff, 0x80, 0x00}},
		{"empty", []byte{}},
		{"one-mebibyte", bytes.Repeat([]byte{0x00, 0xff, 0x80, 0x7f}, 256<<10)},
	}

	writer := &recordingFrameWriter{frames: make(chan recordedFrame, len(cases))}
	detach, err := forwarderB.(AttachmentForwarder).Attach(context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			publisherLog.reset()
			require.NoError(t, forwarderA.Forward(context.Background(), route, PeerClient, "", 2, tc.frame))

			fields := streamPublishFields(t, publisherLog)
			raw, ok := fields["raw"]
			require.True(t, ok, "帧必须以 raw 字段写入 stream")
			require.Equal(t, tc.frame, []byte(raw), "raw 字段必须是原始字节，不是 base64 文本")
			require.NotContains(t, fields, "frame", "不再写入旧的 base64 frame 字段")

			select {
			case received := <-writer.frames:
				require.Equal(t, tc.frame, received.frame)
			case <-time.After(10 * time.Second):
				t.Fatal("跨副本帧没有送达")
			}
		})
	}
}

// Given 一条只有旧 frame 字段（base64 文本）的帧；When 消费到它；Then 按坏帧处理：
// 删掉并确认组消费，不交给 daemon，也不写回执；紧随其后的 raw 好帧照常送达并回执。
func TestRedisForwarderLegacyBase64FrameFieldIsTreatedAsMalformed(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarder := NewRedisForwarder(config, client)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 2)}
	detach, err := forwarder.(AttachmentForwarder).Attach(
		context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	stream := streamKey(route)
	legacy := map[string]any{
		"peer": string(PeerDaemon), "channel": "channel-1", "type": "2",
		"frame": base64.RawStdEncoding.EncodeToString([]byte("legacy-frame")),
		"ack":   "ack-legacy", "ackto": "server-a",
	}
	require.NoError(t, client.XAdd(context.Background(), &goredis.XAddArgs{Stream: stream, Values: legacy}).Err())

	good := map[string]any{
		"peer": string(PeerDaemon), "channel": "channel-1", "type": "2",
		"raw": []byte("good"), "ack": "ack-good", "ackto": "server-a",
	}
	require.NoError(t, client.XAdd(context.Background(), &goredis.XAddArgs{Stream: stream, Values: good}).Err())

	select {
	case received := <-writer.frames:
		require.Equal(t, []byte("good"), received.frame, "旧 base64 帧不许交给 daemon")
	case <-time.After(5 * time.Second):
		t.Fatal("旧帧之后的好帧没有送达")
	}
	requireRelayStreamDrained(t, client, stream)
	require.Empty(t, writer.frames)
	require.Eventually(t, func() bool { return mini.Exists(ackListKey("server-a")) }, time.Second, 10*time.Millisecond)
	acks, err := client.LRange(context.Background(), ackListKey("server-a"), 0, -1).Result()
	require.NoError(t, err)
	require.Equal(t, []string{"ack-good"}, acks)
}
