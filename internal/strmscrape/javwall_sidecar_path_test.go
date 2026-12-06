package strmscrape

import (
	"path/filepath"
	"testing"
)

// TestFindJavSidecarPath 钉住「这一部的侧车在哪」的三档判据。
//
// 为什么要三档（2026-12-07 配套 `-LTX` 进标准命名那件事）：视频名与侧车名
// 由同一份契约算出来（`quality.BuildJavFileName`），正常情况下逐字相同。
// 但**改名可能只成功了一半** —— 上一轮整理把视频改成了 `ABC-123-LTX.mp4`、
// 侧车那条动作却没跑成（网盘拒绝、配额满、执行器中途退出…），于是
// 视频叫 `-LTX`、侧车还叫 `-U`。
//
// 那时候如果只按「主干同名」找，就会**在同一个目录里再写一份** `ABC-123-LTX.json`：
// 一个目录两份侧车，emby 认哪份、生成器挑哪份都不确定，而两份的内容迟早会分家。
// 第三档（同番号）就是为这一档兜底的。
//
// 同时它必须**不能**宽到把别人的侧车配进来：平铺目录里 `ABC-1234.mp4` 与
// `ABC-123.json` 只差一个字符，配错就是把另一部片的元数据写到这一部头上。
func TestFindJavSidecarPath(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		stem  string
		want  string
	}{
		{
			name:  "同名：整理过或本程序写出来的常态",
			files: []string{"ABC-123-LTX.json"}, stem: "ABC-123-LTX",
			want: "ABC-123-LTX.json",
		},
		{
			name:  "主干前缀：侧车比视频多一段后缀",
			files: []string{"ABC-123-LTX-U.json"}, stem: "ABC-123-LTX",
			want: "ABC-123-LTX-U.json",
		},
		{
			name:  "同番号：视频已改成 -LTX、侧车还叫 -U（改名只成功了一半）",
			files: []string{"ABC-123-U.json"}, stem: "ABC-123-LTX",
			want: "ABC-123-U.json",
		},
		{
			name:  "同番号：反过来（侧车已是 -LTX、视频还没改）",
			files: []string{"ABC-123-LTX.json"}, stem: "ABC-123-U",
			want: "ABC-123-LTX.json",
		},
		{
			name:  "前缀不能吃掉隔壁番号：ABC-1234 不是 ABC-123 的侧车",
			files: []string{"ABC-1234.json"}, stem: "ABC-123",
			want: "ABC-123.json", // 找不到 → 返回「该新建」的那条路径
		},
		{
			name:  "一个 json 都没有 → 返回该新建的路径",
			files: nil, stem: "ABC-123-LTX",
			want: "ABC-123-LTX.json",
		},
		{
			name:  "目录里的非 json 一律不算",
			files: []string{"ABC-123-LTX.nfo", "ABC-123-LTX.strm"}, stem: "ABC-123-LTX",
			want: "ABC-123-LTX.json",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range c.files {
				mustWrite(t, filepath.Join(dir, name), `{"schema":"litepan.jav.sidecar/1"}`)
			}
			got := findJavSidecarPath(javScrapeTarget{absDir: dir, stem: c.stem})
			if filepath.Dir(got) != dir {
				t.Fatalf("路径必须在同一层：%q", got)
			}
			if base := filepath.Base(got); base != c.want {
				t.Errorf("侧车路径 = %q，want %q", base, c.want)
			}
		})
	}
}
