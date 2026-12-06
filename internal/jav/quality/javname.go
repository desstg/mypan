package quality

import (
	"regexp"
	"strconv"
	"strings"
)

// 番号资源的标准文件命名。
//
// 这套命名是**两处共用**的契约，所以放在这个纯算法包里：
//
//   - 写侧车时（internal/jav/sidecar.go）用它拼出 `<番号>-UC-4K.json`；
//   - 目录整理时（internal/mediaorganize/javplanner）从**文件名**把它拆回来，
//     不必再去读侧车的内容。
//
// 为什么整理那边靠文件名而不是读 JSON：一次计划要处理几十个作品，逐个把 json
// 从网盘读下来是几十次「解析直链 + 下载」，全压在生成预览这一步上，而且每次
// 读取都是一个会失败的环节（读不到就整目录回落到旧命名）。名字里写着的东西，
// List 一次就拿到了。
//
// 也正因为要拆回来，**算法只能有一份**：两边各写一份的话，将来一边改了
// （加个 -HD 之类），另一边不认，就成了「文件明明在那儿但认不出来」的静默失效。

// Marks 是一颗资源的质量标记，决定名字里的字母段与 4K 段。
//
// 刻意只收这四样：档位再细（UHD/HD）对媒体库没有意义，而它们是用户实际
// 在文件名里区分版本的那几个 —— 同一部片的高清版与破解 4K 版要靠它对上号。
type Marks struct {
	// Uncensored 是「破解/无码」，字母段里的 U。
	Uncensored bool
	// Subtitle 是「中字」，字母段里的 C。
	Subtitle bool
	// FourK 是**真 4K**（角标那一档），单独一段 -4K。
	//
	// 不是四档里的第四档（4K 仍属超清档，见 Tags.FourK 的注释），
	// 只是文件名里要单独标出来。
	FourK bool
	// LTX 是「LTX 修复版」，写成 `-LTX`，**占着 U 的位置**。
	//
	// 它与 Uncensored 互斥、LTX 赢（见 Canonical）：`ltx.png` 那张水印画的字
	// 就是「LTX破解」，破解这层信息它自己已经带了 —— 与
	// `strm.watermarkIDsForSidecar` 里「LTX 与 umr 顶同一个角、LTX 赢」是同一
	// 条口径，不是新发明的一套。
	//
	// 2026-12-07 用户定的：侧车/视频名也要能一眼看出这部是 LTX 版，
	// 所以它进了**标准命名的契约**（两侧算法同时改，见本文件头的说明）。
	// 注意它因此**不再是** `StripLTXMark` 独有的事：`-LTX` 现在会被
	// ParseJavFileName 当成标准后缀吃掉，StripLTXMark 只管分享者那种
	// `_LTX` / `451LTX` / `.LTX.` 的非标准形态。
	LTX bool
}

// Canonical 返回「名字里唯一能表达的那一份标记」。
//
// 只有一条规则：**LTX 与 Uncensored 同时为真时只留 LTX**。
//
// 为什么必须有它而不是在 Suffix 里随手判断：写（Suffix）与读（ParseJavFileName）
// 是同一份契约的两个方向，两边各自「顺手判断一下」就会出现
// `Build({U,LTX}) = "-LTX"` 而 `Parse("-LTX") = {LTX}` 这种不对等 ——
// 幂等性（同一棵树整理两轮得到相同的名字）就靠这条对等撑着。
// 把归一化收成一个函数、两个方向都过它，就不会分家。
func (m Marks) Canonical() Marks {
	if m.LTX {
		m.Uncensored = false
	}
	return m
}

// Suffix 返回标记对应的后缀，**含前导连字符**；一个标记都没有时返回空串。
//
// 顺序固定：字母段（U 在前、C 在后）→ `-4K`；LTX 占字母段里 U 的位置，
// 中字跟在它后面独立一段。所以八种组合是：
//
//	-U  -C  -UC            （普通）
//	-LTX  -LTX-C           （LTX 版；破解已被 LTX 吸收，不再写 U）
//	-4K -U-4K -UC-4K -LTX-4K -LTX-C-4K
//
// 「只带 4K」也得有个名字可叫，不能因为字母段为空就把它吞掉。
func (m Marks) Suffix() string {
	m = m.Canonical()
	var b strings.Builder
	if m.LTX {
		// LTX 独立成段，中字仍单独一段（`-LTX-C`）—— 拼成 `-LTXC` 那种混写
		// 既读不出来，也会让 ParseJavFileName 的「长的先试」表多出一条无意义的边。
		b.WriteString("-LTX")
		if m.Subtitle {
			b.WriteString("-C")
		}
	} else {
		letters := ""
		if m.Uncensored {
			letters += "U"
		}
		if m.Subtitle {
			letters += "C"
		}
		if letters != "" {
			b.WriteString("-")
			b.WriteString(letters)
		}
	}
	if m.FourK {
		b.WriteString("-4K")
	}
	return b.String()
}

// BuildJavFileName 组装标准番号文件名。
//
//	<番号>[-U|-C|-UC|-LTX|-LTX-C][-4K][-cdN]<ext>
//
//	SSIS-444.mp4            什么标记都没有
//	SSIS-444-C.mp4          中字
//	SSIS-444-U.mp4          破解
//	SSIS-444-UC.mp4         破解 + 中字
//	SSIS-444-LTX.mp4        LTX 修复版（破解已被它吸收，不再写 U）
//	SSIS-444-LTX-C.mp4      LTX 修复版 + 中字
//	SSIS-444-4K.mp4         只有 4K
//	SSIS-444-UC-4K.mp4      破解 + 中字 + 4K
//	SSIS-444-LTX-4K.mp4     LTX + 4K
//	SSIS-444-UC-4K-cd2.mp4  第二个分片
//
// ext 原样带上（**不改大小写**，调用方自己决定带不带点）：媒体服务器按扩展名
// 识别类型，把 .mp4 写成 .MP4 没有好处，却可能在大小写敏感的环境里出问题。
// cd <= 0 表示不编号 —— 只有一个视频时加个 -cd1 是噪声。
// 番号为空返回空串，调用方据此知道「拼不出标准名」。
func BuildJavFileName(number string, m Marks, cd int, ext string) string {
	number = strings.TrimSpace(number)
	if number == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(number)
	b.WriteString(m.Suffix())
	if cd > 0 {
		b.WriteString("-cd")
		b.WriteString(strconv.Itoa(cd))
	}
	b.WriteString(ext)
	return b.String()
}

// ParseJavFileName 从文件名把它拆回番号与标记。
//
// 只拆**主名**（扩展名由调用方剥掉），从右往左吃掉认识的后缀：
// `-cdN` → `-4K` → 字母段与 LTX 段（`-UC` / `-U` / `-C` / `-LTX`，可重复吃，
// 所以写侧的 `-LTX-C` 与分享者的 `-C-LTX` 都拆得开），剩下的是番号。
//
// 返回值过 `Marks.Canonical()`：`-U-LTX` 这种两个都写了的形态按「LTX 赢」归一成
// 只有 LTX。写侧本来就只输出 `-LTX`，所以这条只在读别人的名字时才碰得到。
//
// **本函数只做机械拆分，不判断拆出来的是不是真的番号。** 那是调用方的事：
// `internal/mediaorganize/javplanner` 会拿 `javrules.HasCode` 再兜一道 ——
// 那是这个项目里唯一权威的番号识别。不在这里重复一套判据，是因为两套判据
// 迟早会分家，而分家的表现是「同一份文件在设置页试跑里认得出、整理时不认」。
//
// 所以 `ParseJavFileName("4K")` 会老老实实返回 `4K`：它确实是「一个没有标记的
// 主名」。要不要把它当番号，由调用方决定。
//
// 只有「拆完什么都不剩」才算认不出。
func ParseJavFileName(stem string) (number string, m Marks, ok bool) {
	stem = strings.TrimSpace(stem)
	if stem == "" {
		return "", Marks{}, false
	}

	// 分片编号排在最外层，先吃掉。侧车自己不带 cd，但视频名带 —— 同一套拆法
	// 两边都能用，省得分出「拆侧车」和「拆视频」两个几乎一样的函数。
	if cut, ok := trimTrailingCD(stem); ok {
		stem = cut
	}
	// 4K 在字母段之外，顺序固定，所以先于字母段吃。
	if cut, ok := trimSuffixFold(stem, "-4K"); ok {
		m.FourK = true
		stem = cut
	}
	// 字母段与 LTX 段。
	//
	// 用**循环**而不是「一次定型」，是因为写侧 `-LTX-C` 是两段：外层的 C 得先被
	// 吃掉，里面那层 `-LTX` 才露出来。只吃一次的话 `ABC-123-LTX-C` 会剩一个
	// `ABC-123-LTX` 当番号，而它拿去做上行搜索必然搜不到（这个 bug 在
	// `javScrapeNumber` 上真出现过一次，见 strmscrape 的 javScrapeMarks 注释）。
	//
	// 每一轮里**长的先试**：否则 `-UC` 会被 `-U` 匹配掉、剩一个 `C` 挂在番号尾巴上。
	// 上限 4 次足够覆盖「字母段 + LTX + 中字」的全部形态，也顺手挡住
	// `ABC-U-U-U-U` 这种病态名字把番号吃空的可能。
	for i := 0; i < 4; i++ {
		if cut, hit := trimSuffixFold(stem, "-UC"); hit {
			m.Uncensored, m.Subtitle = true, true
			stem = cut
			continue
		}
		if cut, hit := trimSuffixFold(stem, "-U"); hit {
			m.Uncensored = true
			stem = cut
			continue
		}
		if cut, hit := trimSuffixFold(stem, "-C"); hit {
			m.Subtitle = true
			stem = cut
			continue
		}
		if cut, hit := trimSuffixFold(stem, "-LTX"); hit {
			m.LTX = true
			stem = cut
			continue
		}
		break
	}

	stem = strings.TrimSpace(stem)
	if stem == "" {
		return "", Marks{}, false
	}
	return stem, m.Canonical(), true
}

// StripLTXMark 从主名里去掉「LTX 修复版」标记，返回去掉后的主名与有没有改动。
//
//	IPX-680_LTX              → IPX-680
//	IPX-680_LTX-U            → IPX-680-U      （后面那个 -U 留给 ParseJavFileName）
//	PPPD-451LTX              → PPPD-451
//	MISM-305_LTX_restored    → MISM-305-restored
//	IPX-680-LTX              → IPX-680        （标准后缀形态，见下）
//	IPX-680                  → IPX-680        （没这个标记，原样返回）
//
// # 用途：拿主名去反查番号
//
// 用户库里的片子常是**别的项目下载、再用本项目的 STRM 任务同步进本地**的，
// 名字里带着分享者贴的 `_LTX` / `451LTX` / `.LTX.`。那些形态不在标准后缀里，
// `ParseJavFileName` 会把它们当成番号的一部分 —— `IPX-680_LTX` 拿去做上行搜索
// 必然搜不到，那一部就被静默记成「上游没有这一部」（海报墙在线刮削实测）。
//
// # 与 `-LTX` 标准后缀的分工（2026-12-07 起）
//
// `-LTX` 现在是 `BuildJavFileName` 认的标准后缀（见 Marks.LTX），
// `ParseJavFileName` 自己就会把它吃掉。本函数仍会把**任何**独立成词的 ltx
// 一起剥掉，那是**有意的冗余**：它服务的是「取番号」这条路的两个调用方
// （`strmscrape.javScrapeNumberCandidates` 与 `javplanner.numberDirName`），
// 那两个地方对 `_LTX` 与 `-LTX` 的要求完全一样（都要剥），
// 少一个分支就多一种认不出番号的名字。
//
// 也就是说：**它不是命名的另一半**，只是「反查番号」的前置清洗。
// 判定「这一部是不是 LTX」不要用它 —— 用 `Marks.LTX`（标准名）或
// `IsLTX`（任意名字）。
//
// 判据复用 `reLTX`：删掉的是**独立成词**的 ltx 三字母（`XLTX` 那种连写不算），
// 前后紧邻的分隔符一并收走，再把因为删除而并到一起的 `[-_.]{2,}` 折成一个 `-`。
// 只对「本来就有 LTX 标记」的名字做这些整理，其余名字一个字不动。
func StripLTXMark(stem string) (string, bool) {
	if stem == "" || !reLTX.MatchString(stem) {
		return stem, false
	}
	var b strings.Builder
	b.Grow(len(stem))
	last := 0
	for _, m := range reLTX.FindAllStringIndex(stem, -1) {
		start, end := m[0], m[1]
		// 边界字符属于分隔符、不属于 ltx 本身（reLTX 的边界类会把它吃进 match），
		// 直接删整个 match 会连番号两侧的分隔符一起带走（`IPX-680_U-LTX` 之类）。
		if off := strings.Index(strings.ToLower(stem[start:end]), "ltx"); off >= 0 {
			start, end = start+off, start+off+3
		}
		b.WriteString(stem[last:start])
		last = end
	}
	b.WriteString(stem[last:])

	// 折叠因删除而并到一起的分隔符，再去掉首尾悬空的那几个：
	// `IPX-680_-U` → `IPX-680-U`、`IPX-680_` → `IPX-680`。
	out := strings.Trim(reSepRun.ReplaceAllString(b.String(), "-"), "-_. ")
	if out == "" {
		return stem, false // 整串就是 LTX（`LTX` 这种名字）：不是番号，别弄成空串
	}
	return out, true
}

// reSepRun 是「连着两个以上的分隔符」，StripLTXMark 删除标记后用它折成一个 `-`。
var reSepRun = regexp.MustCompile(`[-_.]{2,}`)

// trimTrailingCD 吃掉结尾的 `-cdN`（N 是 1~2 位数字），返回去掉后的串。
func trimTrailingCD(stem string) (string, bool) {
	lower := strings.ToLower(stem)
	idx := strings.LastIndex(lower, "-cd")
	if idx < 0 {
		return stem, false
	}
	digits := stem[idx+3:]
	if digits == "" || len(digits) > 2 {
		return stem, false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return stem, false
		}
	}
	return stem[:idx], true
}

// trimSuffixFold 按**忽略大小写**吃掉结尾的 token，返回去掉后的串。
//
// 忽略大小写是因为文件名经过各种工具的手，`-uc` / `-4k` 都出现过；
// 而番号本体的大小写我们不在这里动（那是调用方的事）。
func trimSuffixFold(stem, token string) (string, bool) {
	if len(stem) < len(token) {
		return stem, false
	}
	cut := stem[:len(stem)-len(token)]
	if !strings.EqualFold(stem[len(stem)-len(token):], token) {
		return stem, false
	}
	return cut, true
}
