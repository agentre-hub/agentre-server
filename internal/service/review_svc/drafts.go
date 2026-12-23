package review_svc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// draftMarkPlan 是用户还没提交的清单标记各自的去向：发布、沿用到当前轮，或因条目已变而丢弃。
type draftMarkPlan struct {
	round           int
	drafts          []plannedMark
	publishedByItem map[string]*sync_entity.SyncObject // 用户在当前轮已发布的标记
}

type plannedMark struct {
	row    *sync_entity.SyncObject
	itemID string
	mark   string
	action review.DraftMarkAction
}

// roundChecklistsOf 取出这份审阅各轮交付时的完成清单。
func roundChecklistsOf(reviewSyncID string, rows []*sync_entity.SyncObject) []review.RoundChecklist {
	var out []review.RoundChecklist
	for _, r := range rows {
		if r == nil || r.IsDeleted() || r.Kind != sync_entity.KindReviewActivity {
			continue
		}
		var p syncwire.ReviewActivityPayload
		if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != reviewSyncID {
			continue
		}
		if p.Kind == review.ActivityCreated || p.Kind == review.ActivityPushed {
			out = append(out, review.RoundChecklist{Round: p.Round, Items: fromChecklistPayloads(p.Checklist)})
		}
	}
	return out
}

func planDraftMarks(cur review.Review, checklists []review.RoundChecklist, rows []*sync_entity.SyncObject) draftMarkPlan {
	plan := draftMarkPlan{round: cur.Round, publishedByItem: map[string]*sync_entity.SyncObject{}}
	rowByID := map[string]*sync_entity.SyncObject{}
	entryByID := map[string]review.DraftMark{}
	var entries []review.DraftMark
	for _, r := range rows {
		if r == nil || r.IsDeleted() || r.Kind != sync_entity.KindReviewMark {
			continue
		}
		var p syncwire.ReviewMarkPayload
		if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != cur.SyncID || p.ActorKind != review.ActorUser {
			continue
		}
		if p.Draft {
			entry := review.DraftMark{SyncID: r.SyncID, Round: p.Round, ItemID: p.ItemID, Mark: p.Mark}
			rowByID[r.SyncID] = r
			entryByID[r.SyncID] = entry
			entries = append(entries, entry)
		} else if p.Round == cur.Round {
			plan.publishedByItem[p.ItemID] = r
		}
	}
	for _, d := range review.ResolveDraftMarks(checklists, cur.Round, entries) {
		entry := entryByID[d.SyncID]
		plan.drafts = append(plan.drafts, plannedMark{
			row: rowByID[d.SyncID], itemID: entry.ItemID, mark: entry.Mark, action: d.Action,
		})
	}
	return plan
}

// effective 是发布之后在当前轮生效的标记。
func (p draftMarkPlan) effective() []review.Mark {
	var out []review.Mark
	for _, d := range p.drafts {
		if d.action == review.DraftMarkPublish || d.action == review.DraftMarkCarry {
			out = append(out, review.Mark{
				Round: p.round, ItemID: d.itemID, ActorKind: review.ActorUser, Mark: d.mark, Draft: true,
			})
		}
	}
	return out
}

// publish 按去向落库：每个条目至多留一条已发布标记，失效与显式清除的草稿落墓碑。
// 返回写入的最高版本号与真正发布出去的标记。须在事务内调用。
func (p draftMarkPlan) publish(ctx context.Context, userID, now int64) (maxVer int64, published []plannedMark, err error) {
	remove := func(row *sync_entity.SyncObject) error {
		v, err := tombstoneRow(ctx, userID, row, now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		return nil
	}
	write := func(row *sync_entity.SyncObject, fields map[string]any) error {
		v, err := mergeAndWriteRow(ctx, userID, row, fields)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		return nil
	}
	for _, d := range p.drafts {
		if d.action == review.DraftMarkDiscard {
			if err := remove(d.row); err != nil {
				return 0, nil, err
			}
			continue
		}
		pub := p.publishedByItem[d.itemID]
		if d.mark == review.MarkNone {
			if err := remove(d.row); err != nil {
				return 0, nil, err
			}
			if pub != nil {
				if err := remove(pub); err != nil {
					return 0, nil, err
				}
			}
			continue
		}
		if pub != nil {
			if err := write(pub, map[string]any{"mark": d.mark, "updatetime": now}); err != nil {
				return 0, nil, err
			}
			if err := remove(d.row); err != nil {
				return 0, nil, err
			}
		} else if err := write(d.row, map[string]any{"round": p.round, "draft": false, "updatetime": now}); err != nil {
			return 0, nil, err
		}
		published = append(published, d)
	}
	return maxVer, published, nil
}

// publishDraftThreads 逐条发布草稿对话串（只改 draft / updatetime，保留未知字段）。
func publishDraftThreads(ctx context.Context, userID int64, rows []*sync_entity.SyncObject, now int64) (int64, error) {
	var maxVer int64
	for _, r := range rows {
		v, err := mergeAndWriteRow(ctx, userID, r, map[string]any{"draft": false, "updatetime": now})
		if err != nil {
			return 0, err
		}
		maxVer = max(maxVer, v)
	}
	return maxVer, nil
}

// publishedDrafts 是随一条概览评论发出的草稿，零值表示这条评论没带草稿。
type publishedDrafts struct {
	version     int64
	hasContent  bool
	conclusions string   // 清单标记，并进消息正文
	messages    []string // 每条行评论一段
}

// publishUserDrafts 发布用户在这份审阅上的全部草稿，不产生结论。须在事务内调用。
func publishUserDrafts(ctx context.Context, userID int64, cur review.Review, now int64) (publishedDrafts, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{
		sync_entity.KindReviewActivity, sync_entity.KindReviewThread,
		sync_entity.KindReviewComment, sync_entity.KindReviewMark,
	})
	if err != nil {
		return publishedDrafts{}, err
	}

	type draftThread struct {
		row     *sync_entity.SyncObject
		payload syncwire.ReviewThreadPayload
	}
	type threadComment struct {
		syncID  string
		payload syncwire.ReviewCommentPayload
	}
	var threads []draftThread
	comments := map[string][]threadComment{}
	for _, r := range rows {
		if r == nil || r.IsDeleted() {
			continue
		}
		switch r.Kind {
		case sync_entity.KindReviewThread:
			var p syncwire.ReviewThreadPayload
			if json.Unmarshal([]byte(r.Payload), &p) == nil && p.ReviewSyncID == cur.SyncID && p.Draft {
				threads = append(threads, draftThread{row: r, payload: p})
			}
		case sync_entity.KindReviewComment:
			var p syncwire.ReviewCommentPayload
			if json.Unmarshal([]byte(r.Payload), &p) == nil && p.ReviewSyncID == cur.SyncID && p.ThreadSyncID != "" {
				comments[p.ThreadSyncID] = append(comments[p.ThreadSyncID], threadComment{syncID: r.SyncID, payload: p})
			}
		}
	}
	slices.SortFunc(threads, func(a, b draftThread) int {
		return cmp.Or(cmp.Compare(a.payload.Createtime, b.payload.Createtime), cmp.Compare(a.row.SyncID, b.row.SyncID))
	})

	checklists := roundChecklistsOf(cur.SyncID, rows)
	itemTitles := map[string]string{}
	for _, cl := range checklists {
		if cl.Round == cur.Round {
			for _, it := range cl.Items {
				itemTitles[it.ID] = it.Title
			}
		}
	}

	var out publishedDrafts
	threadRows := make([]*sync_entity.SyncObject, 0, len(threads))
	for _, th := range threads {
		threadRows = append(threadRows, th.row)
		cms := comments[th.row.SyncID]
		slices.SortFunc(cms, func(a, b threadComment) int {
			return cmp.Or(cmp.Compare(a.payload.Createtime, b.payload.Createtime), cmp.Compare(a.syncID, b.syncID))
		})
		if len(cms) == 0 {
			// 评论行还没同步上来：至少把位置告诉会话，不投一条空消息。
			cms = []threadComment{{}}
		}
		for _, cm := range cms {
			out.messages = append(out.messages, buildCommentMessage(cur, th.row.SyncID, &th.payload,
				itemTitles[th.payload.ItemID], cm.payload.Body, fromAttachmentPayloads(cm.payload.Attachments)))
		}
	}
	threadVer, err := publishDraftThreads(ctx, userID, threadRows, now)
	if err != nil {
		return publishedDrafts{}, err
	}
	markVer, marks, err := planDraftMarks(cur, checklists, rows).publish(ctx, userID, now)
	if err != nil {
		return publishedDrafts{}, err
	}
	out.version = max(threadVer, markVer)
	out.hasContent = len(threadRows) > 0 || len(marks) > 0
	if len(marks) > 0 {
		lines := []string{"完成清单结论："}
		for _, m := range marks {
			label := "认可"
			if m.mark == review.MarkChanges {
				label = "要改"
			}
			lines = append(lines, fmt.Sprintf("- [%s] %s：%s", m.itemID, itemTitles[m.itemID], label))
		}
		out.conclusions = strings.Join(lines, "\n")
	}
	return out, nil
}

// bodyWith 把清单标记并进消息正文。
func (p publishedDrafts) bodyWith(body string) string {
	if p.conclusions == "" {
		return body
	}
	if strings.TrimSpace(body) == "" {
		return p.conclusions
	}
	return body + "\n\n" + p.conclusions
}

// appendTo 把各条行评论接在消息后面：一次发出只打扰会话一次。
func (p publishedDrafts) appendTo(message string) string {
	parts := p.messages
	if message != "" {
		parts = append([]string{message}, parts...)
	}
	return strings.Join(parts, "\n\n")
}

// buildCommentMessage 渲染发给交付会话的评论消息；th 为 nil 时是概览普通评论。
func buildCommentMessage(
	r review.Review, threadSyncID string, th *syncwire.ReviewThreadPayload,
	itemTitle, body string, atts []review.Attachment,
) string {
	in := review.CommentMessageInput{
		ReviewSyncID: r.SyncID,
		Title:        r.Title,
		ThreadSyncID: threadSyncID,
		ActorKind:    review.ActorUser,
		Body:         body,
		Attachments:  atts,
	}
	if th != nil {
		in.Anchor = th.Anchor
		in.Path = th.Path
		in.Side = th.Side
		in.StartLine = th.StartLine
		in.EndLine = th.EndLine
		in.X = th.X
		in.Y = th.Y
		in.ItemID = th.ItemID
		in.ItemTitle = itemTitle
	}
	return review.CommentMessage(in)
}
