package audit_entity

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEntry_Check(t *testing.T) {
	cases := []struct {
		name    string
		in      *Entry
		wantErr error
	}{
		{"有效操作", &Entry{ActorID: 1, Action: ActionBan}, nil},
		{"未知操作", &Entry{ActorID: 1, Action: "explode"}, ErrActionInvalid},
		{"空操作", &Entry{ActorID: 1}, ErrActionInvalid},
		{"没有操作者", &Entry{Action: ActionBan}, ErrActorMissing},
		{"nil", nil, ErrActorMissing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.in.Check()
			if c.wantErr == nil {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, c.wantErr)
		})
	}
}

// 操作类型是固定的字面量集合：检查用的谓词只认这一组，接一个新操作要同时放宽 Check，
// 否则审计表里会出现写不出去的操作名，而那次管理操作本该因为「记不下就不执行」被拒。
func TestIsAction(t *testing.T) {
	assert.True(t, IsAction(ActionUpdateSettings))
	assert.False(t, IsAction("update_setting"))
}
