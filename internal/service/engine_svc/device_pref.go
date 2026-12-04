package engine_svc

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// device_pref 是一台设备的账号级偏好（规格 2026-11-25「设备页」）：AgentredFingerprint 装设备
// 指纹（账号内自然键，sync_svc.hasNaturalKey），正文是 syncwire.DevicePrefPayload
// {labels, sort_order}。控制台没有「这台电脑」，也没有本机优先开关——设备顺序就是账号顺序，
// 共享派发函数（workspace_svc 的派发计划）读的是同一份。
//
// 参与派发的只有存活的桌面端与 agentred；cli、web 等调用方设备不出现在设备顺序里。整份顺序
// 交给共享规则 dispatch.OrderDevices：位次相同时按指纹，没有偏好行的设备按指纹排在有偏好的
// 那些之后——与派发计划同一份。

// DevicePrefView 是设备顺序里的一台设备与它的标签。
type DevicePrefView struct {
	DeviceID    int64
	Fingerprint string
	Name        string
	// Kind 是 device_entity.KindDesktop / KindAgentred。
	Kind   string
	Labels []string
}

// maxDeviceLabels / maxDeviceLabelRunes 是一台设备的标签上限（浏览器输入的防线；桌面端的
// 标签编辑同样是短词）。
const (
	maxDeviceLabels     = 32
	maxDeviceLabelRunes = 64
)

// devicePrefState 是一次读到的设备与偏好行。
type devicePrefState struct {
	devices []*device_entity.Device
	prefs   map[string]*sync_entity.SyncObject
}

// isDispatchDevice 判一台设备参不参与派发：存活的桌面端或 agentred。
func isDispatchDevice(d *device_entity.Device) bool {
	return d.IsActive() && (d.Kind == device_entity.KindDesktop || d.Kind == device_entity.KindAgentred)
}

func loadDevicePrefs(ctx context.Context, userID int64) (*devicePrefState, error) {
	devices, err := device_repo.Device().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{syncwire.KindDevicePref})
	if err != nil {
		return nil, err
	}
	st := &devicePrefState{prefs: map[string]*sync_entity.SyncObject{}}
	for _, d := range devices {
		if isDispatchDevice(d) {
			st.devices = append(st.devices, d)
		}
	}
	for _, row := range rows {
		if row.IsDeleted() || row.AgentredFingerprint == "" {
			continue
		}
		if cur := st.prefs[row.AgentredFingerprint]; cur == nil || row.ID < cur.ID {
			st.prefs[row.AgentredFingerprint] = row
		}
	}
	return st, nil
}

func decodePref(row *sync_entity.SyncObject) syncwire.DevicePrefPayload {
	var p syncwire.DevicePrefPayload
	if row != nil {
		_ = json.Unmarshal([]byte(row.Payload), &p)
	}
	if p.Labels == nil {
		p.Labels = []string{}
	}
	return p
}

// ordered 是设备顺序，整份交给共享规则 dispatch.OrderDevices：位次小的在前，相同时按指纹，
// 没有位次的排在最后、彼此也按指纹——与派发计划同一份顺序。
func (st *devicePrefState) ordered() []*device_entity.Device {
	fingerprints := make([]string, 0, len(st.devices))
	byFingerprint := make(map[string]*device_entity.Device, len(st.devices))
	for _, d := range st.devices {
		fingerprints = append(fingerprints, d.Fingerprint)
		byFingerprint[d.Fingerprint] = d
	}
	places := make([]dispatch.DevicePlace, 0, len(st.prefs))
	for fp, row := range st.prefs {
		places = append(places, dispatch.DevicePlace{Fingerprint: fp, SortOrder: decodePref(row).SortOrder})
	}
	out := make([]*device_entity.Device, 0, len(st.devices))
	for _, fp := range dispatch.OrderDevices(fingerprints, places, "") {
		if d := byFingerprint[fp]; d != nil {
			out = append(out, d)
		}
	}
	return out
}

func (st *devicePrefState) views() []DevicePrefView {
	ordered := st.ordered()
	out := make([]DevicePrefView, 0, len(ordered))
	for _, d := range ordered {
		out = append(out, DevicePrefView{
			DeviceID: d.ID, Fingerprint: d.Fingerprint, Name: d.EffectiveName(), Kind: d.Kind,
			Labels: decodePref(st.prefs[d.Fingerprint]).Labels,
		})
	}
	return out
}

func (s *profileSvc) ListDevicePrefs(ctx context.Context, userID int64) ([]DevicePrefView, error) {
	st, err := loadDevicePrefs(ctx, userID)
	if err != nil {
		return nil, err
	}
	return st.views(), nil
}

// ReorderDevices 把账号设备顺序改成 fingerprints（拖动之后浏览器交出的新顺序）。没提到的参与
// 设备按原来的相对次序接在后面；重复的、不参与派发的指纹当场拒。只写位次变了的偏好行与缺的
// 偏好行，所有行在一个事务里，提交之后广播一次。
func (s *profileSvc) ReorderDevices(ctx context.Context, userID int64, fingerprints []string) ([]DevicePrefView, error) {
	var out []DevicePrefView
	err := s.writeDevicePrefs(ctx, userID, func(st *devicePrefState) ([]prefWrite, error) {
		known := map[string]bool{}
		for _, d := range st.devices {
			known[d.Fingerprint] = true
		}
		seen := map[string]bool{}
		order := make([]string, 0, len(st.devices))
		for _, fp := range fingerprints {
			if !known[fp] || seen[fp] {
				return nil, i18n.NewError(ctx, code.InvalidParameter)
			}
			seen[fp] = true
			order = append(order, fp)
		}
		for _, d := range st.ordered() {
			if !seen[d.Fingerprint] {
				order = append(order, d.Fingerprint)
			}
		}
		var next []prefWrite
		for i, fp := range order {
			p := decodePref(st.prefs[fp])
			if st.prefs[fp] != nil && p.SortOrder == i {
				continue
			}
			p.SortOrder = i
			next = append(next, prefWrite{fingerprint: fp, pref: p})
		}
		return next, nil
	}, order(&out))
	return out, err
}

// SetDeviceLabels 整组替换一台设备的标签（去掉首尾空白、空串与重复）。已有偏好行只改 labels；
// 没有的新建一行，位次是它此刻在设备顺序里的位置（顺序因此不变）。
func (s *profileSvc) SetDeviceLabels(ctx context.Context, userID int64, fingerprint string, labels []string) ([]DevicePrefView, error) {
	clean := make([]string, 0, len(labels))
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l == "" || slices.Contains(clean, l) {
			continue
		}
		if len([]rune(l)) > maxDeviceLabelRunes {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		clean = append(clean, l)
	}
	if len(clean) > maxDeviceLabels {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	var out []DevicePrefView
	err := s.writeDevicePrefs(ctx, userID, func(st *devicePrefState) ([]prefWrite, error) {
		position := slices.IndexFunc(st.ordered(), func(d *device_entity.Device) bool { return d.Fingerprint == fingerprint })
		if position < 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		p := decodePref(st.prefs[fingerprint])
		if st.prefs[fingerprint] == nil {
			p.SortOrder = position
		}
		p.Labels = clean
		return []prefWrite{{fingerprint: fingerprint, pref: p}}, nil
	}, order(&out))
	return out, err
}

// prefWrite 是规划出的一行偏好写入。
type prefWrite struct {
	fingerprint string
	pref        syncwire.DevicePrefPayload
}

// order 交出一个把写完之后的设备顺序记进 out 的回调。
func order(out *[]DevicePrefView) func(*devicePrefState) {
	return func(st *devicePrefState) { *out = st.views() }
}

// writeDevicePrefs 是两条写路径共用的骨架：在锁住账号序列的事务里读设备与偏好行（同账号的
// 上行与直写在此串行，读到的就是最新的），由 plan 算出每台设备要写成的偏好，逐行按 JSON 键合并
// 落库（存着的未知键原样保留），提交之后广播一次并交回新的设备顺序。
func (s *profileSvc) writeDevicePrefs(
	ctx context.Context, userID int64,
	plan func(*devicePrefState) ([]prefWrite, error),
	done func(*devicePrefState),
) error {
	var (
		final   *devicePrefState
		version int64
	)
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		st, err := loadDevicePrefs(ctx, userID)
		if err != nil {
			return err
		}
		next, err := plan(st)
		if err != nil {
			return err
		}
		for _, w := range next {
			row := st.prefs[w.fingerprint]
			if row == nil {
				now := s.now()
				row = &sync_entity.SyncObject{
					UserID: userID, Kind: syncwire.KindDevicePref, SyncID: orgwrite.NewSyncID(now),
					AgentredFingerprint: w.fingerprint, Createtime: now, Payload: `{}`,
				}
			}
			payload, err := orgwrite.MergeFields(row.Payload, map[string]any{
				"labels": w.pref.Labels, "sort_order": w.pref.SortOrder,
			})
			if err != nil {
				return err
			}
			row.Payload = payload
			if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
				return err
			}
			st.prefs[w.fingerprint] = row
			version = max(version, row.Version)
		}
		final = st
		return nil
	}); err != nil {
		return err
	}
	if version > 0 {
		orgwrite.Broadcast(ctx, userID, version)
	}
	done(final)
	return nil
}
