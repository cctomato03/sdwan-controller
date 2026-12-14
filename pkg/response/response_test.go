package response

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// TestFailMapsTooManyRequestsToHTTP429 回归：限流错误必须以 429 出网，
// 否则 Agent 侧 IsTransient 不会退避重试，而是按不可重试直接退出进程，
// 破坏 ZTP 安全等待（技术指标 43）。
func TestFailMapsTooManyRequestsToHTTP429(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/public/sdwan/enroll", nil)
	Fail(c, errs.ErrTooManyReqs)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("限流 HTTP 状态 = %d，期望 %d", w.Code, http.StatusTooManyRequests)
	}
	if !errors.As(errs.Normalize(errs.ErrTooManyReqs), new(*errs.AppError)) {
		t.Fatal("ErrTooManyReqs 应归一化为 AppError")
	}
}
