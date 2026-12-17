package review_svc

import (
	"context"
	"errors"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

// ErrVersionConflict 表示并发写入导致同步对象版本冲突，可重试重算派生字段。
var ErrVersionConflict = errors.New("review_svc: version conflict")

// isRetryableConflict 判断错误是否为并发版本冲突或数据库死锁（MySQL 1213 / 身份唯一键冲突）。
func isRetryableConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrVersionConflict) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "Error 1213") ||
		strings.Contains(msg, "Deadlock found") ||
		strings.Contains(msg, "uk_sync_objects_identity")
}

// mapReviewError 把 pkg/syncwire/review 的结构化规则错误一次性映射为本服务的业务码。
// 其余非规则错误原样上抛，不掩盖底层存储失败。
func mapReviewError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var re *review.Error
	if !errors.As(err, &re) {
		return err
	}
	switch re.Code {
	case review.ErrNothingToReview.Code:
		return i18n.NewError(ctx, code.ReviewNothingToReview)
	case review.ErrNothingNew.Code:
		return i18n.NewError(ctx, code.ReviewNothingNew)
	case review.ErrNeedsReason.Code:
		return i18n.NewError(ctx, code.ReviewNeedsReason)
	case review.ErrTooMany.Code:
		return i18n.NewError(ctx, code.ReviewTooMany)
	case review.ErrTooLarge.Code:
		return i18n.NewError(ctx, code.ReviewTooLarge)
	case review.ErrNeedsContent.Code:
		return i18n.NewError(ctx, code.ReviewNeedsContent)
	case review.ErrNeedsFixer.Code:
		return i18n.NewError(ctx, code.ReviewNeedsFixer)
	case review.ErrMarksNotApproved.Code:
		return i18n.NewError(ctx, code.ReviewMarksNotApproved)
	case review.ErrStaleRound.Code:
		return i18n.NewError(ctx, code.ReviewStaleRound)
	case review.ErrNotOpen.Code:
		return i18n.NewError(ctx, code.ReviewNotOpen)
	case review.ErrNotReviewer.Code:
		return i18n.NewError(ctx, code.ReviewNotReviewer)
	case review.ErrHasVerdict.Code:
		return i18n.NewError(ctx, code.ReviewHasVerdict)
	case review.ErrLastReviewer.Code:
		return i18n.NewError(ctx, code.ReviewLastReviewer)
	case review.ErrNoCode.Code:
		return i18n.NewError(ctx, code.ReviewNoCode)
	case review.ErrNotApproved.Code:
		return i18n.NewError(ctx, code.ReviewNotApproved)
	case review.ErrSourceMoved.Code:
		return i18n.NewError(ctx, code.ReviewSourceMoved)
	case review.ErrWrongStatus.Code:
		return i18n.NewError(ctx, code.ReviewWrongStatus)
	case review.ErrAmbiguousID.Code:
		return i18n.NewError(ctx, code.ReviewAmbiguousID)
	case review.ErrNotFound.Code:
		return i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	case review.ErrInvalidInput.Code:
		return i18n.NewError(ctx, code.InvalidParameter)
	default:
		return i18n.NewError(ctx, code.InvalidParameter)
	}
}
