package logx

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// error 值进 Details 以前会被 JSON 序列化成 {}，排查时看不到失败原因。
func TestRecordToEntrySerializesErrorAttr(t *testing.T) {
	r := slog.NewRecord(time.Unix(1700000000, 0), slog.LevelError, "jav ltx catalog round failed", 0)
	r.AddAttrs(slog.Any("err", errors.New("trawl 返回 500: Scrape deadline exceeded")))
	r.AddAttrs(slog.Any("wrapped", fmt.Errorf("%w（Turnstile 验证失败）", errors.New("LTX 站点的人机验证未通过"))))

	e := recordToEntry(r, nil, nil)
	if got := e.Details["err"]; got != "trawl 返回 500: Scrape deadline exceeded" {
		t.Fatalf("err 字段不是错误文本: %#v", got)
	}
	if got := e.Details["wrapped"]; got != "LTX 站点的人机验证未通过（Turnstile 验证失败）" {
		t.Fatalf("wrap 后的错误文本不对: %#v", got)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("序列化日志条目失败: %v", err)
	}
	if !strings.Contains(string(raw), "Scrape deadline exceeded") {
		t.Fatalf("日志 JSON 里看不到失败原因: %s", raw)
	}
	if strings.Contains(string(raw), `"err":{}`) {
		t.Fatalf("err 仍然是空对象: %s", raw)
	}
}
