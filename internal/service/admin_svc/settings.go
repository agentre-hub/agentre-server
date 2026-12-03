package admin_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/service/setting_svc"
)

// SettingsView 是全部运行设置的当前值与代码缺省值，键都是分节名。
type SettingsView struct {
	Values   map[string]json.RawMessage
	Defaults map[string]json.RawMessage
}

// SettingsSave 是一次保存的结果：Errors 非空即校验失败（什么都没写）；否则 Values 是
// 保存后该分节的 JSON。
type SettingsSave struct {
	Values json.RawMessage
	Errors []runtimesettings.FieldError
}

// Settings 读出每一节的当前值与缺省值。两者都来自进程内的设置持有人，不查库。
func (s *adminSvc) Settings(context.Context) SettingsView {
	return SettingsView{
		Values:   runtimesettings.AllSectionsJSON(runtimesettings.Current()),
		Defaults: runtimesettings.AllSectionsJSON(runtimesettings.Defaults()),
	}
}

// SaveSettings 把一个分节交给设置服务：字段校验、落库与审计都在那一次保存里（同一事务）。
// 交回的是**保存后**该分节的 JSON，即别的副本重载后也会读到的那个规范形状。
func (s *adminSvc) SaveSettings(
	ctx context.Context, actor setting_svc.Actor, section string, values json.RawMessage,
) (SettingsSave, error) {
	fieldErrs, err := s.settingSvc().Save(ctx, actor, section, values)
	if err != nil {
		return SettingsSave{}, err
	}
	if len(fieldErrs) > 0 {
		return SettingsSave{Errors: fieldErrs}, nil
	}
	saved, err := runtimesettings.SectionJSON(runtimesettings.Current(), section)
	if err != nil {
		return SettingsSave{}, err
	}
	return SettingsSave{Values: saved}, nil
}
