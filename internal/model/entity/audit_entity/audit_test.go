package audit_entity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// 操作类型是固定的字面量集合：接一个新操作就放宽一次 Check，否则审计表里会出现写不出去的
// 操作名，而那次管理操作本该因为「记不下就不执行」被拒。
func TestActions_AreTheDeclaredOnes(t *testing.T) {
	assert.Len(t, Actions(), 11)
	for _, action := range Actions() {
		assert.NoError(t, (&Entry{ActorID: 1, Action: action}).Check(), action)
	}
	assert.True(t, IsAction(ActionUpdateSettings))
	assert.False(t, IsAction("update_setting"))
}

func TestEntry_DetailStaysRawJSON(t *testing.T) {
	detail := json.RawMessage(`{"reason":"spam"}`)
	e := &Entry{ActorID: 1, Action: ActionBan, Detail: detail}
	require.NoError(t, e.Check())
	assert.JSONEq(t, `{"reason":"spam"}`, string(e.Detail))
}
