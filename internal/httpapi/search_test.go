package httpapi

import (
	"net/http"
	"testing"
)

// 设计稿 §8.2 冻结的契约是 /api/messages/search，实现里又加了简写 /api/search。
// 两条路径必须都能命中，且 search 不能被 {id} 路由截走（否则会返回 400「id 必须是正整数」）。
func TestSearchRouteAliases(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"/api/search?q=abc", "/api/messages/search?q=abc"} {
		resp := h.get(t, p, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s 状态码 = %d，期望 200", p, resp.StatusCode)
		}
	}
}

func TestSearchRejectsEmptyKeyword(t *testing.T) {
	h := newHarness(t)
	resp := h.get(t, "/api/search?q=", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("空关键词状态码 = %d，期望 400", resp.StatusCode)
	}
}
