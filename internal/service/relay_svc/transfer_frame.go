package relay_svc

import (
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre-server/internal/pkg/relaywire"
)

// transferKind 是一帧端口转发通知的种类；transferNone 即不是转发帧。
type transferKind int

const (
	transferNone transferKind = iota
	// transferData 是一条流上的响应头、数据或上行确认。
	transferData
	// transferClosed 是一条流的收尾。
	transferClosed
	// transferRevoked 是映射撤销。它不属于某条流，跟着转发数据排队，免得越过已经发出、还没
	// 送到的正文。
	transferRevoked
)

// 帧里要认的几个字段号，取自共享协议的描述符。
var (
	frameNotificationField = fieldNumber((&agentrewire.RpcFrame{}).ProtoReflect(), "notification")
	transferFields         = func() map[protowire.Number]transferKind {
		notification := (&agentrewire.RpcNotification{}).ProtoReflect()
		return map[protowire.Number]transferKind{
			fieldNumber(notification, "port_forward_response"):   transferData,
			fieldNumber(notification, "port_forward_data"):       transferData,
			fieldNumber(notification, "port_forward_upload_ack"): transferData,
			fieldNumber(notification, "port_forward_closed"):     transferClosed,
			fieldNumber(notification, "port_forward_revoked"):    transferRevoked,
		}
	}()
	transferStreamIDField = fieldNumber((&agentrewire.PortForwardDataNotification{}).ProtoReflect(), "stream_id")
)

func fieldNumber(message protoreflect.Message, name protoreflect.Name) protowire.Number {
	field := message.Descriptor().Fields().ByName(name)
	if field == nil {
		panic("relay_svc: wire field " + string(name) + " is missing")
	}
	return field.Number()
}

// classifyTransfer 认出端口转发的通知，并交出它的流号。它只走外层三级字段，不解正文：每一帧
// 都要过一遍。认不出的一律当普通帧。
func classifyTransfer(frame []byte) (transferKind, string) {
	notification, ok := lengthDelimitedField(frame, func(n protowire.Number) bool { return n == frameNotificationField })
	if !ok {
		return transferNone, ""
	}
	kind := transferNone
	payload, ok := lengthDelimitedField(notification, func(n protowire.Number) bool {
		kind = transferFields[n]
		return kind != transferNone
	})
	if !ok {
		return transferNone, ""
	}
	if kind == transferRevoked {
		return kind, ""
	}
	streamID, ok := lengthDelimitedField(payload, func(n protowire.Number) bool { return n == transferStreamIDField })
	if !ok || len(streamID) == 0 || !utf8.Valid(streamID) {
		return transferNone, ""
	}
	return kind, string(streamID)
}

// lengthDelimitedField 交出第一个满足 match 的变长字段。
func lengthDelimitedField(message []byte, match func(protowire.Number) bool) ([]byte, bool) {
	for len(message) > 0 {
		number, wireType, n := protowire.ConsumeTag(message)
		if n < 0 {
			return nil, false
		}
		message = message[n:]
		if wireType == protowire.BytesType && match(number) {
			value, size := protowire.ConsumeBytes(message)
			return value, size >= 0
		}
		size := protowire.ConsumeFieldValue(number, wireType, message)
		if size < 0 {
			return nil, false
		}
		message = message[size:]
	}
	return nil, false
}

// transferInterruptedReason 是中继自己收掉一条流时的收尾原因。对端把 eof 之外的原因都当作
// 没送完。
const transferInterruptedReason = "relay_interrupted"

// interruptedFrame 替设备给这条流写一条收尾，说明它没送完。
func interruptedFrame(streamID string) []byte {
	// 流号已经验过是合法 UTF-8（classifyTransfer），编码因此不会失败。
	frame, _ := relaywire.EncodeFrame(&agentrewire.RpcFrame{Body: &agentrewire.RpcFrame_Notification{
		Notification: &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardClosed{
			PortForwardClosed: &agentrewire.PortForwardClosedNotification{
				StreamId: streamID, Reason: transferInterruptedReason,
				Message: "port forward: the relay could not deliver the whole stream",
			},
		}},
	}})
	return frame
}
