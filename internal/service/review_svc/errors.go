package review_svc

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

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
	case review.ErrNoNewCommits.Code:
		return i18n.NewError(ctx, code.ReviewNoNewCommits)
	case review.ErrNeedsContent.Code:
		return i18n.NewError(ctx, code.ReviewNeedsContent)
	case review.ErrNeedsFixer.Code:
		return i18n.NewError(ctx, code.ReviewNeedsFixer)
	case review.ErrNotOpen.Code:
		return i18n.NewError(ctx, code.ReviewNotOpen)
	case review.ErrNotReviewer.Code:
		return i18n.NewError(ctx, code.ReviewNotReviewer)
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
