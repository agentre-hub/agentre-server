package relay_svc

// deliveredHistory 是一条 stream 记住多少个投过的帧。重复的那一份总是紧跟着原来那份：每条通道
// 等到回执才发下一帧，两份之间最多隔着别的通道各一帧。
const deliveredHistory = 1024

// deliveredFrames 记住一条 stream 上最近投成的帧，按回执号认：每一帧的回执号都不同。
//
// 同一帧会不止一次来到消费循环：发布方的 Redis 客户端没等到 XADD 的应答就会重发，而第一次
// 可能已经写进去了；帧投给了收件人、回执却没写成时，它还留在 PEL 里等着重读。端口转发的数据
// 没有序号，多投一次就是文件里多出一段。
type deliveredFrames struct {
	seen map[string]struct{}
	ring []string
	next int
}

func newDeliveredFrames() *deliveredFrames {
	return &deliveredFrames{seen: map[string]struct{}{}}
}

func (d *deliveredFrames) add(ack string) {
	if _, ok := d.seen[ack]; ok {
		return
	}
	d.seen[ack] = struct{}{}
	if len(d.ring) < deliveredHistory {
		d.ring = append(d.ring, ack)
		return
	}
	delete(d.seen, d.ring[d.next])
	d.ring[d.next] = ack
	d.next = (d.next + 1) % deliveredHistory
}

// deliverOnce 把一帧交给本副本上的收件人；已经交过的不再交，按送到了算。
func (f *redisForwarder) deliverOnce(stream, ack string, peer Peer, channelID string, messageType int, frame []byte) error {
	f.mu.Lock()
	history := f.delivered[stream]
	duplicate := false
	if history != nil {
		_, duplicate = history.seen[ack]
	}
	f.mu.Unlock()
	if duplicate {
		return nil
	}
	if err := f.deliver(stream, peer, channelID, messageType, frame); err != nil {
		return err
	}
	if history != nil {
		f.mu.Lock()
		history.add(ack)
		f.mu.Unlock()
	}
	return nil
}
