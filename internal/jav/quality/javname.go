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

	// 先把**非标准形态**的 LTX 标记统一成 `-LTX`（2026-12-11）。
	//
	// 用户库里那些名字是别的项目下载、或分享者自己贴的，同一个标记有四五种写法：
	// `SSIS-926_LTX` / `SSIS-926_LTX-U` / `PPPD-451LTX` / `MISM-305.LTX.`。
	// 下面那一整套只认标准后缀 `-LTX`，不先归一的话它们全被当成番号的一部分，
	// 于是番号变成 `SSIS-926_LTX` —— 拿去做上行搜索必然搜不到，而整理那边
	// 还会因为它与侧车的番号对不上、误判成「不是同一部片」。
	//
	// 归一放在这里（而不是每处调用自己处理），是因为「读名字」只有这一个入口：
	// 侧车解析、视频解析、番号反查全走它。归一之后下面的循环只面对 `-LTX` 一种形态。
	stem = normalizeForParse(stem)
	// 分片编号排在最外层，先吃掉。侧车自己不带 cd，但视频名带 —— 同一套拆法
	// 两边都能用，省得分出「拆侧车」和「拆视频」两个几乎一样的函数。
	if cut, ok := trimTrailingCD(stem); ok {
		stem = cut
	}
	// 4K 标记也有非标准写法（`_4K` / `.4K` / 紧贴），与 LTX 同一个道理：
	// 不先归一会留下 `IPX-680-LTX_-4K` 这种半归一的名字。
	stem = normalize4KMark(stem)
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

// normalize4KMark 把名字**末尾**非标准写法的 4K 标记统一成 `-4K`。
//
//	IPX-680_4K       → IPX-680-4K
//	IPX-680.4K       → IPX-680-4K
//	IPX-680 4K       → IPX-680-4K
//	IPX-680-4K       → 原样（已标准）
//	IPX-680          → 原样
//	4K-IPX-680       → 原样（前缀写法不是后缀标记，不碰）
//
// # 为什么只处理末尾
//
// `-4K` 在标准命名里固定排最后（见 BuildJavFileName 的顺序），实际遇到的
// 非标准写法也都在末尾。只做后缀判断，就不必在改写后维护下标 —— 少一类错。
//
// # 为什么需要它
//
// `-4K` 的识别要求连字符，而分享者的名字常写成 `_4K`。不归一是这个结果：
// `IPX-680-LTX_4K` → `IPX-680-LTX_-4K`（LTX 那段归一了、4K 那段没有，
// 中间还多一个下划线）。归一顺序是先 LTX 后 4K，所以这里看到的已经是
// `IPX-680-LTX_4K` 这个形态。
func normalize4KMark(stem string) string {
	if len(stem) < 2 || !strings.EqualFold(stem[len(stem)-2:], "4k") {
		return stem
	}
	head := stem[:len(stem)-2]
	// 前缀是字母/数字 → 属于番号本体（`Q4K`），不是标记。
	if head != "" && isASCIILetterOrDigit(head[len(head)-1]) {
		return stem
	}
	// 已经是 `-4K`：原样（幂等）。
	if strings.HasSuffix(head, "-") {
		return stem
	}
	head = trimTrailingSeparators(head)
	if head == "" {
		// 整串就是 `4K` 或 `_4K`：不是番号上的标记，别改。
		return stem
	}
	return head + "-4K"
}

// isASCIILetterOrDigit 报告这个字节是不是 ASCII 字母或数字。
func isASCIILetterOrDigit(c byte) bool {
	return isASCIILetter(c) || (c >= '0' && c <= '9')
}

// normalizeForParse 是 ParseJavFileName 入口处的那一道归一（独立成函数只是为了少写一点）。
func normalizeForParse(stem string) string {
	out, _ := NormalizeLTXMark(stem)
	return out
}

// NormalizeLTXMark 把名字里**非标准写法的** LTX 标记统一成 `-LTX`。
//
// 第二个返回值表示有没有改动（幂等：已经是 `-LTX` 的串返回原串 + false）。
//
//	SSIS-926_LTX          → SSIS-926-LTX, true
//	SSIS-926_LTX-U        → SSIS-926-LTX-U, true      （后面那截原样保留）
//	SSIS-926_U_LTX        → SSIS-926-U-LTX, true
//	PPPD-451LTX           → PPPD-451-LTX, true
//	MISM-305.LTX.         → MISM-305-LTX., true
//	MISM-305_LTX_restored → MISM-305-LTX_restored, true
//	SSIS-926-LTX          → 原样, false（已经是标准形态）
//	SSIS-926              → 原样, false（没有这个标记）
//	XLTX-100              → 原样, false（`XLTX` 里那三个字母不独立成词）
//
// # 判据
//
// 复用 `reLTX` 的语义（独立成词的 `ltx` 三字母，前后只被「非字母」隔开），
// 与 IsLTX / LTXMarked 是同一条判据 —— 两套判据迟早分家，而分家的表现是
// 「认得出是 LTX、名字却不归一」。
//
// # 谁在用
//
//   - `ParseJavFileName` 开头：先归一，后面那套「只认 -LTX」的拆法才吃得到它。
//     `SSIS-926_LTX` 不归一的话会被当成番号 `SSIS-926_LTX`，拿去做上行搜索
//     必然搜不到，整理那边还会误判成「与侧车不是同一部片」。
//   - `javrules.RenameFilename`（**无侧车**那条改名路）：它不做标准番号命名，
//     只按规则收拾字符，于是 `_LTX` 会原样留下 —— 同一部片在库里就有两种写法。
//
// # 为什么只动分隔符，不动番号本体
//
// `_` `.` 那种分隔符换成 `-`；已经紧贴字母的（`451LTX`）补一个 `-` 上去。
// 番号本体的字符一个都不碰。
func NormalizeLTXMark(stem string) (string, bool) {
	if stem == "" || !reLTX.MatchString(stem) {
		return stem, false
	}
	lower := strings.ToLower(stem)
	out := stem
	// 从后往前替换，避免改动影响前面的下标。
	for i := len(lower); i >= 0; {
		idx := strings.LastIndex(lower[:i], "ltx")
		if idx < 0 {
			break
		}
		i = idx
		// 自己按位置算边界，不用 reLTX 的 match 区间 —— 那个区间会把前后的
		// 分隔符一起吃进去，直接删会把番号两侧的分隔符也带走。
		if !isLTXBoundaryBefore(lower, idx) || !isLTXBoundaryAfter(lower, idx+3) {
			continue
		}
		out = rewriteLTXAt(out, idx, idx+3)
	}
	// ⚠️ 这里**不能提前返回**：`SSIS-926-LTX-UC` 这种名字的 LTX 段本来就在标准位置
	//（rewriteLTXAt 改不动它），但右边那个 UC 还等着被吸收。提前返回会让它原样漏过去。
	//
	// 把 `-LTX-U` / `-LTX-U` 这种**右侧**的 U 段吃掉 —— LTX 已经覆盖了它。
	// 左侧的 U 在 rewriteLTXAt 里吸收（`SSIS-926_U_LTX`），右侧在这里统一收口：
	// 只在一个地方做「LTX 之后跟 U」，逻辑才不会有第二种走向。
	out = trimUTokenAfterLTX(out)
	// 归一过程中可能留下 `-LTX_-4K` 这种「下划线紧跟连字符」的冗余组合：
	// 4K 那段是用户替换规则（`4K` → `-4K`）加上去的，而原名的 `_` 还在。
	// 这里把 `_-` 折成 `-`（只收一个方向：`_` 后面跟 `-`）。
	out = collapseSepRun(out)
	if out == stem {
		return stem, false
	}
	return out, true
}

// collapseSepRun 把「下划线紧跟连字符」折成一个连字符。
//
//	IPX-680-LTX_-4K  → IPX-680-LTX-4K
//	ABC-123_-4K      → ABC-123-4K
//	ABC-123          → 原样
//
// 只处理 `_-`（下划线后跟连字符）这一种：反方向 `-_` 不在实际数据里出现，
// 而 `--` 的折叠属于改名规则那一步（junk/替换/压缩空格），不在这里越权。
func collapseSepRun(s string) string {
	if !strings.Contains(s, "_-") {
		return s
	}
	return strings.ReplaceAll(s, "_-", "-")
}

// trimUTokenAfterLTX 去掉紧跟在 `-LTX` 后面的独立 `U` 段。
//
//	IPX-680-LTX-U   → IPX-680-LTX
//	IPX-680-LTX_U   → IPX-680-LTX
//	IPX-680-LTX-UC  → IPX-680-LTX      （UC 里的 U 被 LTX 覆盖，C 保留在下一轮）
//	IPX-680-LTX-C   → 原样（C 是另一个维度，不吸收）
//
// 只处理「紧跟在 LTX 之后」的那一段，别处一个字不动。
func trimUTokenAfterLTX(s string) string {
	lower := strings.ToLower(s)
	idx := strings.LastIndex(lower, "ltx")
	if idx < 0 {
		return s
	}
	tail := s[idx+3:]
	// 尾巴必须以分隔符开头，才谈得上「紧跟一段标记」。
	if tail == "" || (tail[0] != '-' && tail[0] != '_' && tail[0] != '.') {
		return s
	}
	rest := tail[1:]
	if len(rest) == 0 {
		return s
	}
	// 吃 U / UC 段（大小写无关），后面要么结束、要么还是分隔符。
	//
	// ⚠️ `UC` 里那个 C **要留着**：中字是另一个维度，`-LTX-UC` 的正确结果是
	// `-LTX-C`。只把 U 去掉，C 还原回去。
	for _, token := range []string{"UC", "U"} {
		if len(rest) < len(token) || !strings.EqualFold(rest[:len(token)], token) {
			continue
		}
		after := rest[len(token):]
		if after != "" && after[0] != '-' && after[0] != '_' && after[0] != '.' {
			return s // `LTX-USER` 那种：整段是词的一部分，不是标记
		}
		if token == "UC" {
			return s[:idx+3] + "-C" + after
		}
		return s[:idx+3] + after
	}
	return s
}

// isLTXBoundaryBefore 报告 idx 之前那个字符算不算「LTX 标记的左边界」。
//
// 判据与 `reLTX` 完全一致：**前面不是字母**就算边界。于是
// `SSIS-926_LTX`（`_`）、`PPPD-451LTX`（数字 `1`）、串首三种都成立，
// 而 `XLTX` 里那三个字母前面是字母 `X`，不算独立 token。
//
// 对齐 reLTX 是有意的：判定「这一部是不是 LTX」用的是它，归一必须认同一批名字 ——
// 否则会出现「认得出是 LTX、名字却不归一」这种自相矛盾的状态。
func isLTXBoundaryBefore(s string, idx int) bool {
	if idx == 0 {
		return true
	}
	return !isASCIILetter(s[idx-1])
}

// isLTXBoundaryAfter 报告 idx 之后那个字符算不算「LTX 标记的右边界」。
//
// 同样对齐 `reLTX`：**后面不是字母**就算边界（数字、分隔符、串尾）。
func isLTXBoundaryAfter(s string, idx int) bool {
	if idx >= len(s) {
		return true
	}
	return !isASCIILetter(s[idx])
}

// endsWithRelocatableMark 报告 head 末尾是不是 `4K` / `cdN` 这种「排在 LTX 前面
// 就需要重排」的标记段。
//
// `SSIS-926`（数字）→ false，那是番号本体。
// `SSIS-926_C`（单字母）→ false，那是一个合法标记段，留在原处就行。
// `IPX-680_U_4K` → true，4K 该排在 LTX 之后。
// `IPX-680-cd1` → true，分片号也在最后。
func endsWithRelocatableMark(head string) bool {
	lower := strings.ToLower(head)
	if strings.HasSuffix(lower, "-4k") || strings.HasSuffix(lower, "_4k") || strings.HasSuffix(lower, ".4k") {
		return true
	}
	// `cdN`：连字符（或下划线/点）后面跟 `cd` + 1~2 位数字，且顶到串尾。
	for _, sep := range []byte{'-', '_', '.'} {
		idx := strings.LastIndexByte(lower, sep)
		if idx < 0 {
			continue
		}
		seg := lower[idx+1:]
		if len(seg) < 3 || len(seg) > 4 || !strings.HasPrefix(seg, "cd") {
			continue
		}
		digits := seg[2:]
		allDigit := true
		for i := 0; i < len(digits); i++ {
			if digits[i] < '0' || digits[i] > '9' {
				allDigit = false
				break
			}
		}
		if allDigit {
			return true
		}
	}
	return false
}

// isASCIILetter 报告这个字节是不是 ASCII 字母。
//
// 只看 ASCII 是因为 `reLTX` 的 `[^a-z]` 在 Go 正则里对 UTF-8 多字节字符
// 也是逐字节比较的；这里跟着它走，两边判据才严格等价。
func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// rewriteLTXAt 把 [start,end) 这段 `ltx` 连同它左边的标记段改写成 `-LTX`。
//
// 左边只留**至多一个** `-`，右边原样 —— 因为右边可能还是 `-C` / `-4K` / `-cd1`，
// 那些交给 ParseJavFileName 继续吃。
//
// # LTX 吸收左边的 U / C 段（2026-12-11，用户明确要求）
//
// `-LTX` 是 `-U`（破解）的**加强版** —— 那张水印本来就写着「LTX破解」，LTX 版
// 一定同时是无码的。所以 `SSIS-926_U_LTX` 该收敛成 `SSIS-926-LTX`，而不是
// 留着 `SSIS-926_U-LTX` 这种「两个都写」的形态。这与写入端的
// `Marks.Canonical()`（`-U-LTX` → `-LTX`）是同一条口径，两处保持一致。
//
// 但 `-C`（中字）**不吸收**：它是另一个维度，`-LTX-C` 是合法输出形态
//（`BuildJavFileName` 就会写它）。
//
//	SSIS-926_LTX        → SSIS-926-LTX        （吃掉 `_`）
//	SSIS-926_U_LTX      → SSIS-926-LTX        （连同 `U` 段一起收敛）
//	SSIS-926_UC_LTX     → SSIS-926-LTX        （UC 同理：两个都被 LTX 覆盖）
//	SSIS-926_C_LTX      → SSIS-926_C-LTX      （中字保留，只规范 LTX 那段）
//	SSIS-926.LTX.       → SSIS-926-LTX.       （尾部 `.` 原样留给调用方）
//	PPPD-451LTX         → PPPD-451-LTX        （左边无分隔符，补一个 `-`）
func rewriteLTXAt(s string, start, end int) string {
	head := s[:start]
	// 1) 丢掉紧挨 ltx 的那一串分隔符（`_` `.` `空格` `-`）。
	head = trimTrailingSeparators(head)
	// 2) 若紧邻的是 `U` / `UC`（单个 token），把 U 那段去掉 —— 它被 LTX 覆盖了。
	//
	//    ⚠️ **C 不能丢**：中字是另一个维度，`-UC-LTX` 的正确结果是 `-LTX-C`
	//    而不是 `-LTX`（Subtitle 那个标记还得留着，见 TestParseJavFileNameTolerance
	//    的 MRSS-104-UC-LTX 用例）。所以吸收 UC 时把 C 还原回去。
	keepC := false
	if cut, ok := trimTrailingLetterToken(head, "UC"); ok {
		head = trimTrailingSeparators(cut)
		keepC = true
	} else if cut, ok := trimTrailingLetterToken(head, "U"); ok {
		head = trimTrailingSeparators(cut)
	}
	// 3) 吸收完（或本来就没什么可吸收）之后，head 末尾若还挂着 `4K` / `cdN` 这种
	//    **排在 LTX 前面**的标记段 —— **这一整段都不动**，原样返回。
	//
	//    为什么不硬啃：`IPX-680_U_4K_LTX` 的信息是「U + 4K + LTX」三段，而标准顺序是
	//    `<番号>-LTX-4K`。把它摆正得同时搬动 4K，那是**重排**而不是「统一 LTX 段的分隔符」，
	//    已经超出本函数的职责。保持原样之后，`strmscrape.javScrapeMarks` 那条
	//    「剥掉 LTX 再认后缀」的路会把它读成 U + 4K（见 TestJavScrapeMarksSurviveLTXMark）。
	//
	//    ⚠️ 只挡 `4K` / `cdN` 这两种。末尾是数字（`SSIS-926`）或单个字母（`SSIS-926_C`）
	//    都照常归一 —— 那是番号本体 / 一个合法标记段，不需要重排。
	if head != "" && endsWithRelocatableMark(head) {
		return s
	}
	// 4) 左边补一个 `-`：已以 `-` 结尾就不重复；串首（head 为空）也不加，
	//    免得 `LTX-C` 这种名字变成 `-LTX-C`。
	if head != "" && head[len(head)-1] != '-' {
		head += "-"
	}
	out := head + "LTX"
	if keepC {
		out += "-C"
	}
	return out + s[end:]
}

// trimTrailingSeparators 去掉尾部连续的分隔符（`-` `_` `.` 空格）。
//
// `-` 也算：`IPX-680-U-LTX` 走到这里时 head 是 `IPX-680-U-`，不把那个 `-`
// 去掉的话，下一步的 token 判断会看到「结尾是 `-`」而不是 `U`，U 就吸收不掉。
func trimTrailingSeparators(s string) string {
	for len(s) > 0 {
		c := s[len(s)-1]
		if c == '-' || c == '_' || c == '.' || c == ' ' {
			s = s[:len(s)-1]
			continue
		}
		break
	}
	return s
}

// trimTrailingLetterToken 按忽略大小写吃掉结尾的 token，且要求 token **前面
// 紧挨着的是分隔符或串首** —— 这样 `ABC-123U` 里的 `U` 不会被误当成标记段
//（番号可能以字母结尾，`123U` 是番号的一部分）。
//
// 返回去掉后的串与是否命中。
func trimTrailingLetterToken(s, token string) (string, bool) {
	if len(s) < len(token) {
		return s, false
	}
	cut := s[:len(s)-len(token)]
	if !strings.EqualFold(s[len(s)-len(token):], token) {
		return s, false
	}
	if cut != "" {
		prev := cut[len(cut)-1]
		if prev != '-' && prev != '_' && prev != '.' && prev != ' ' {
			return s, false
		}
	}
	return cut, true
}
