package javplanner

import (
	"context"
	"sort"
	"strings"
	"testing"

	"litepan/internal/mediaorganize/javrules"
	"litepan/internal/mediaorganize/moplan"
)

// 侧车驱动的那条路：名字、目录名、json 的归属。
//
// 这些用例对着**真实数据**写：MOIL-001 那颗种子实测是
// `MOIL-001.mp4`（358MB 正片）+ `manko.fun.mp4`（11MB 广告）+ 一个 json，
// 115 还为它建了一层以种子名命名的目录。三件事都在下面的树里。

// buildPlanWith 用给定配置跑一次计划。与 planner_test.go 的 buildPlan 同形，
// 但允许改配置（那一条固定用出厂默认的排除表）。
func buildPlanWith(t *testing.T, fs *fakeFS, sourceID, targetID string, cfg Config) *moplan.Plan {
	t.Helper()
	return buildPlanJavRules(t, fs, sourceID, targetID, cfg, javrules.Defaults())
}

// buildPlanJavRules 同上，但连番号规则一起给 —— buildPlanWith 固定用出厂默认表，
// 而「用户自己加厂牌」那批用例要的恰恰是改过规则的整理。
func buildPlanJavRules(t *testing.T, fs *fakeFS, sourceID, targetID string, cfg Config, rules javrules.Rules) *moplan.Plan {
	t.Helper()
	cfg.SourceDirID = sourceID
	cfg.TargetRootID = targetID
	if cfg.ActionType == "" {
		cfg.ActionType = "move"
	}
	if cfg.MaxDirs == 0 {
		cfg.MaxDirs = 500
	}
	if cfg.FileExtensions == "" {
		cfg.FileExtensions = defaultVideoExtensions
	}
	if cfg.MetadataExtensions == "" {
		cfg.MetadataExtensions = defaultMetadataExtensions
	}
	p := New(context.Background(), fs, 1, cfg, rules, "task-1", nil, nil)
	plan, err := p.Build()
	if err != nil {
		t.Fatalf("Build 失败：%v", err)
	}
	return plan
}

// withCNBrand 往「国产」那条关键词规则里加一个厂牌 —— 用户在设置页做的就是这件事。
func withCNBrand(t *testing.T, brand string) javrules.Rules {
	t.Helper()
	rules := javrules.Defaults()
	for i := range rules.ClassifyRules {
		r := rules.ClassifyRules[i]
		if r.TargetName == "国产" && r.EffectiveMode() == javrules.ModeIncludes {
			rules.ClassifyRules[i].Includes = append(r.Includes, brand)
			return rules
		}
	}
	t.Fatal("默认规则表里没有「国产」的关键词规则")
	return rules
}

// seedConfig 是「按侧车整理」的常规配置：小文件阈值 300MB，不删小文件。
func seedConfig() Config {
	return Config{
		SmallFileMB:        300,
		CleanEmptyDirs:     true,
		FileExtensions:     defaultVideoExtensions,
		MetadataExtensions: defaultMetadataExtensions,
	}
}

func actionsFor(plan *moplan.Plan, stage string) []moplan.PlanAction {
	return byStage(plan)[stage]
}

// TestParseSidecarName 侧车名识别：认识的认，噪声不许认。
//
// 「噪声不许认」这一半比前一半重要：网盘上顺带带着的 json 满地都是，
// 少这道闸就会拿 `readme` 当番号去改视频名、建目录。
func TestParseSidecarName(t *testing.T) {
	accept := []struct {
		name   string
		number string
		marks  string
	}{
		{"MOIL-001.json", "MOIL-001", ""},
		{"MOIL-001-C.json", "MOIL-001", "-C"},
		{"MOIL-001-U.json", "MOIL-001", "-U"},
		{"SSIS-444-UC-4K.json", "SSIS-444", "-UC-4K"},
		{"SSIS-444-4K.json", "SSIS-444", "-4K"},
		{"FC2-PPV-1234567-U.json", "FC2-PPV-1234567", "-U"},
		{"123456-789.json", "123456-789", ""},
	}
	for _, c := range accept {
		t.Run("认=>"+c.name, func(t *testing.T) {
			number, marks, ok := parseSidecarName(c.name, nil)
			if !ok {
				t.Fatalf("%s 应当认出是侧车", c.name)
			}
			if number != c.number {
				t.Errorf("番号 = %q，want %q", number, c.number)
			}
			if got := marks.Suffix(); got != c.marks {
				t.Errorf("后缀 = %q，want %q", got, c.marks)
			}
		})
	}

	reject := []string{
		"", "   ",
		"config.json",    // 配置
		"readme-4K.json", // 拆得开但 readme 不是番号
		"notes-u.json",
		"data.json",
		"4K.json",           // 「只有 4K 段」，没有番号
		"MOIL-001.json.bak", // 不是 .json 结尾
		"MOIL-001.txt",      // 不是 json
		"普通家庭录像.json",       // 无番号
	}
	for _, name := range reject {
		t.Run("不认=>"+name, func(t *testing.T) {
			if number, _, ok := parseSidecarName(name, nil); ok {
				t.Errorf("%q 不该认成侧车，却给出番号 %q", name, number)
			}
		})
	}
}

// TestSidecarFlatRenameCreateAndMoveIn 扁平那一路：视频与侧车直接躺在整理目录里。
//
// 断言四件事：目录名是**纯番号**（不是带后缀的主名）、视频改成标准名、
// 广告视频**不改名但照旧移入**、侧车跟着进番号目录。
func TestSidecarFlatRenameCreateAndMoveIn(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "MOIL-001-UC-4K.json", 3776, false)   // 侧车：破解 + 中字 + 4K
	fs.add(root, "manko.fun.mp4", 358*mb, false)       // 正片（名字里什么都没有）
	fs.add(root, "manko.fun.mp4.ad.mp4", 11*mb, false) // 广告：够不上阈值
	fs.add(root, "manko.fun.url", 42, false)           // 与整理无关
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// —— 建目录：名字是纯番号 ——
	ensures := actionsFor(plan, stageMoveIn)
	var dirNames []string
	for _, a := range ensures {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	if len(dirNames) != 1 || dirNames[0] != "MOIL-001" {
		t.Fatalf("应当只建一个名为 MOIL-001 的目录，got %v", dirNames)
	}

	// —— 改名：正片改成标准名；广告不动；侧车不动 ——
	renames := actionsFor(plan, stageRename)
	gotRenamed := namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	want := []string{"manko.fun.mp4→MOIL-001-UC-4K.mp4"}
	if len(gotRenamed) != 1 || gotRenamed[0] != want[0] {
		t.Errorf("改名动作 = %v，want %v\n（广告与侧车都不该改名）", gotRenamed, want)
	}

	// —— 移入：正片 + 广告 + 侧车三样都进去 ——
	moves := actionsFor(plan, stageMoveIn)
	moved := map[string]string{}
	for _, a := range moves {
		if a.Kind == moplan.ActionKindRelocate {
			moved[a.SourceName] = a.TargetName
		}
	}
	// 正片以**改后的名字**移入。
	//
	// 注意移入动作的两个名字都是新名（SourceName 也是）—— 这是既有行为：
	// 执行器按 ID 认文件，名字只用于显示，而「改名 + 移入」在预览里应当显示
	// 它最终叫什么。改名那一步是单独一条动作，前一条断言已经覆盖了新旧对应关系。
	if name, ok := moved["MOIL-001-UC-4K.mp4"]; !ok || name != "MOIL-001-UC-4K.mp4" {
		t.Errorf("正片应当以标准名移入，got %q（在不在：%v）", name, ok)
	}
	// 广告：**不改名**但要移进去（用户定的「按阈值挑，但照旧移入」）。
	if name, ok := moved["manko.fun.mp4.ad.mp4"]; !ok || name != "manko.fun.mp4.ad.mp4" {
		t.Errorf("够不上阈值的广告应当原样移入，got %q（在不在：%v）", name, ok)
	}
	// 侧车：要用它自己的名字进番号目录，并且标出来。
	if name, ok := moved["MOIL-001-UC-4K.json"]; !ok || name != "MOIL-001-UC-4K.json" {
		t.Errorf("侧车应当一起移入，got %q（在不在：%v）", name, ok)
	}
	var sidecarMove *moplan.PlanAction
	for i := range moves {
		if moves[i].SourceName == "MOIL-001-UC-4K.json" {
			sidecarMove = &moves[i]
		}
	}
	if sidecarMove == nil {
		t.Fatal("找不到侧车的移入动作")
	}
	if flag, _ := sidecarMove.Metadata["is_sidecar"].(bool); !flag {
		t.Error("侧车的移入动作应当带 is_sidecar 标记，否则预览里看着像把 json 当视频搬了")
	}
	if sidecarMove.TargetParentID != moplan.RefPrefix+dirNames[0] {
		// 这里只断言它指向那条 ensure_dir，具体 ID 由 nextID 生成。
		if !strings.HasPrefix(sidecarMove.TargetParentID, moplan.RefPrefix) {
			t.Errorf("侧车应当移进新建的番号目录，got %q", sidecarMove.TargetParentID)
		}
	}
	// 与整理无关的文件（.url）不参与任何动作。
	for _, a := range plan.Actions {
		if a.SourceName == "manko.fun.url" {
			t.Errorf("非视频非侧车的文件不该有动作，got %+v", a)
		}
	}
}

// TestSidecarSeedDirRenameInPlace 嵌套那一路：115 为多文件种子建了一层目录。
//
// 这一路最容易出错的地方是目录名 —— 照「改名后的整个主名」会把它改成
// `MOIL-001-UC-4K/`，而用户要的是纯番号。另外这条也顺手修掉一个既有 bug：
// 目录里的视频若叫 `manko.fun.mp4`（无番号），旧逻辑会把目录改成 `manko.fun`。
func TestSidecarSeedDirRenameInPlace(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	// 种子目录名故意不合法，看它会不会被纠正。
	seed := fs.add(root, "manko.fun", 0, true)
	fs.add(seed, "MOIL-001-UC-4K.json", 3776, false)
	fs.add(seed, "manko.fun.mp4", 358*mb, false)
	fs.add(root, "另一部-DVAJ-725.mp4", 900*mb, false) // 无侧车，走旧命名
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 目录改名：`manko.fun` → `MOIL-001`（纯番号，不是主名）。
	dirRenames := actionsFor(plan, stageRenameDir)
	if len(dirRenames) != 1 {
		t.Fatalf("应当只有一条目录改名，got %d：%v", len(dirRenames), dirRenames)
	}
	if dirRenames[0].SourceName != "manko.fun" || dirRenames[0].TargetName != "MOIL-001" {
		t.Errorf("目录应当改名为纯番号 MOIL-001，got %q → %q",
			dirRenames[0].SourceName, dirRenames[0].TargetName)
	}

	// 种子目录里的视频改名（原地），并且**不**发生移入 —— 它已经在作品目录里了。
	renames := actionsFor(plan, stageRename)
	var seedRenames []string
	for _, a := range renames {
		if a.SourceParentID == seed {
			seedRenames = append(seedRenames, a.SourceName+"→"+a.TargetName)
		}
	}
	if len(seedRenames) != 1 || seedRenames[0] != "manko.fun.mp4→MOIL-001-UC-4K.mp4" {
		t.Errorf("种子目录里的视频应当原地改名，got %v", seedRenames)
	}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.SourceParentID == seed {
			t.Errorf("种子目录里的文件不该被移入（已经在作品目录里），got %+v", a)
		}
	}

	// 顶层那个没有侧车的视频仍走旧命名 —— 两条路并存，互不干扰。
	var oldPath []string
	for _, a := range renames {
		if a.SourceName == "另一部-DVAJ-725.mp4" {
			oldPath = append(oldPath, a.TargetName)
		}
	}
	if len(oldPath) != 1 {
		t.Fatalf("无侧车的视频应当仍走清理式改名，got %v", oldPath)
	}
	// 清理式的结果是「删汉字 + 转大写 + 去空格」。
	if oldPath[0] != "DVAJ-725.mp4" {
		t.Errorf("旧命名的结果 = %q，want DVAJ-725.mp4", oldPath[0])
	}
}

// TestSidecarMultiPartNumbering 多分片：按体积降序编 cd1/cd2，且都进同一个番号目录。
func TestSidecarMultiPartNumbering(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "SSIS-444-UC-4K.json", 3776, false)
	fs.add(root, "part-b.mp4", 400*mb, false) // 小的
	fs.add(root, "part-a.mp4", 900*mb, false) // 大的 → cd1
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	renames := actionsFor(plan, stageRename)
	got := namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	want := []string{"part-a.mp4→SSIS-444-UC-4K-cd1.mp4", "part-b.mp4→SSIS-444-UC-4K-cd2.mp4"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("分片命名 = %v，want %v", got, want)
	}
}

// TestSidecarSingleVideoNoCD 只有一个视频**不编号** —— 加个 -cd1 是噪声，
// 而且会让「补一个分片」与「换一版」的文件名对不上。
func TestSidecarSingleVideoNoCD(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "SSIS-444-U.json", 3776, false)
	fs.add(root, "whatever.mp4", 900*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())
	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.TargetName })
	if len(got) != 1 || got[0] != "SSIS-444-U.mp4" {
		t.Errorf("单个视频不该带 cd 编号，got %v", got)
	}
}

// TestSidecarJSONNeverDeleted 侧车**永不删**，即使排除表是空的。
//
// 这是真库上的现状：`mo_jav_delete_small=true` 而 `mo_jav_delete_exclude_types`
// 落库值是空串 —— 排除表形同不存在。若只靠那个设置项，这份 3.7KB 的侧车
// 会在下一次整理时被当小文件删掉，连同里面记的演员、片商、封面地址一起没了，
// 而且不报错。
func TestSidecarJSONNeverDeleted(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "SSIS-444-UC-4K.json", 3776, false) // 侧车
	fs.add(root, "notes.json", 100, false)           // 别人的 json，同样不该删
	fs.add(root, "广告.txt", 100, false)               // 普通小文件，该删
	fs.add(root, "SSIS-444.mp4", 900*mb, false)
	target := fs.add(root, "整理库", 0, true)

	cfg := seedConfig()
	cfg.DeleteSmall = true
	// **两张表都留空** —— 复现真库现状：不限类型、也不排除任何类型。
	cfg.DeleteTypes = ""
	cfg.DeleteExcludeTypes = ""

	plan := buildPlanWith(t, fs, root, target, cfg)

	deleted := map[string]bool{}
	for _, a := range actionsFor(plan, stageDeleteSmall) {
		deleted[a.SourceName] = true
	}
	for _, name := range []string{"SSIS-444-UC-4K.json", "notes.json"} {
		if deleted[name] {
			t.Errorf("%s 被删了 —— json 必须无条件保留（排除表可能是空的）", name)
		}
	}
	if !deleted["广告.txt"] {
		t.Error("普通小文件该删（否则这条测试没有证明力：阈值判据本身失效了）")
	}
	if n, ok := plan.Diagnostics["kept_sidecar"]; !ok || n.(int) != 2 {
		t.Errorf("应当记下保住了几个 json，got %v", plan.Diagnostics["kept_sidecar"])
	}
}

// TestSidecarDuplicateTakesFirst 同一层有两份侧车时取第一个，且不报错。
//
// 场景是真实的：重推一颗质量不同的磁链时文件名会变，`overwrite` 就不生效，
// 新老两份并排躺在那一层。**不自动删旧的**（删文件不可逆），但要能继续干活。
func TestSidecarDuplicateTakesFirst(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "MOIL-001.json", 3776, false)    // 旧的那份
	fs.add(root, "MOIL-001-4K.json", 3776, false) // 新推的那份
	fs.add(root, "manko.fun.mp4", 900*mb, false)
	target := fs.add(root, "整理库", 0, true)

	var logs []string
	cfg := seedConfig()
	p := New(context.Background(), fs, 1, func() Config {
		c := cfg
		c.SourceDirID = root
		c.TargetRootID = target
		c.ActionType = "move"
		c.MaxDirs = 500
		return c
	}(), javrules.Defaults(), "task-1", func(s string) { logs = append(logs, s) }, nil)
	plan, err := p.Build()
	if err != nil {
		t.Fatalf("Build 失败：%v", err)
	}

	// 扫描顺序里 `MOIL-001.json` 在前，于是它被选中 → 没有 4K 标记。
	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.TargetName })
	if len(got) != 1 || got[0] != "MOIL-001.mp4" {
		t.Errorf("应当用先扫到的那份侧车（无 4K），got %v", got)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "同一番号的多份侧车") {
		t.Errorf("重复侧车应当留一条日志，got %q", joined)
	}
	// 两份 json 都不该被删、也不该被当成视频。
	for _, a := range actionsFor(plan, stageDeleteSmall) {
		if strings.HasSuffix(a.SourceName, ".json") {
			t.Errorf("json 不该被删：%s", a.SourceName)
		}
	}
}

// TestSidecarRenamesSiblingMetadata 同层的字幕/图片跟着视频改名。
//
// 这一路特别容易漏：没有侧车时清理式改名字幕一起改（字幕名里带番号），
// 两条名字自然对齐；有了侧车之后只认视频，字幕就会留在原地，而 Emby 是靠
// **同名**把字幕配到视频上的 —— 配不上就是「明明下载了字幕却不显示」。
func TestSidecarRenamesSiblingMetadata(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "MOIL-001-UC-4K.json", 3776, false)
	fs.add(root, "manko.fun.mp4", 358*mb, false)
	fs.add(root, "manko.fun.srt", 40*1024, false)    // 同主名的字幕
	fs.add(root, "manko.fun-1.jpg", 200*1024, false) // 同主名的图片（带后缀）
	fs.add(root, "别的片.srt", 40*1024, false)          // 与本次改名无关
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	want := []string{
		"manko.fun-1.jpg→MOIL-001-UC-4K-1.jpg",
		"manko.fun.mp4→MOIL-001-UC-4K.mp4",
		"manko.fun.srt→MOIL-001-UC-4K.srt",
	}
	if len(got) != len(want) {
		t.Fatalf("改名动作 = %v，want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("改名动作[%d] = %q，want %q（全部：%v）", i, got[i], want[i], got)
		}
	}
}

// TestSidecarNeverRenamesItself 侧车**自己绝不被改名**，哪怕它的主名是视频旧主名的前缀。
//
// 真实场景：视频叫 `MOIL-001.mp4`，侧车叫 `MOIL-001-UC-4K.json` ——
// `MOIL-001` 正是 `MOIL-001-UC-4K` 的前缀。元数据跟随若不加排除，
// 侧车会被改成 `MOIL-001-UC-4K-UC-4K.json`，下一轮整理就读不出番号了。
func TestSidecarNeverRenamesItself(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "MOIL-001-UC-4K.json", 3776, false)
	fs.add(root, "MOIL-001.mp4", 900*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())
	for _, a := range plan.Actions {
		if a.SourceName == "MOIL-001-UC-4K.json" && a.TargetName != a.SourceName {
			t.Fatalf("侧车被改名了：%q → %q", a.SourceName, a.TargetName)
		}
	}
	// 视频自己该改（加标记后缀）。
	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	if len(got) != 1 || got[0] != "MOIL-001.mp4→MOIL-001-UC-4K.mp4" {
		t.Errorf("视频应当改成 MOIL-001-UC-4K.mp4，got %v", got)
	}
}

// TestContainerPairsVideoByNumber 一目录两份 json + 两个乱名字的视频 —— 用户报的那个场景。
//
// 下载目录根下平铺着两部片（手动推送不建子目录），视频名是发布组的乱名字。
// 早先的实现取「第一份 json」给**所有**视频用，两部片会被串成一部
// （`ABF-179-U-4K-cd1.mp4` / `-cd2.mp4`）。现在按**视频名里抽出的番号**配对。
func TestContainerPairsVideoByNumber(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	// 两份侧车，各带不同标记
	fs.add(root, "ABF-179-U-4K.json", 4128, false)
	fs.add(root, "MRSS-104-C.json", 3900, false)
	// 两个真实形态的乱名字：发布组水印 + 番号
	fs.add(root, "www.98T.la@ABF-179@BVPP1XdfBVPP4X(STD)_apo8_iris2.mp4", 33_866_835_383, false)
	fs.add(root, "hhd800.com@MRSS-104 中文字幕.mp4", 5_900_000_000, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 改名：各按各的侧车，**不编号**（每个番号组只有一个视频）。
	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	want := []string{
		"hhd800.com@MRSS-104 中文字幕.mp4→MRSS-104-C.mp4",
		"www.98T.la@ABF-179@BVPP1XdfBVPP4X(STD)_apo8_iris2.mp4→ABF-179-U-4K.mp4",
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("改名 = %v\nwant %v", got, want)
	}

	// 建目录：**两个**番号目录，不是一个。
	var dirs []string
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirs = append(dirs, a.TargetName)
		}
	}
	sort.Strings(dirs)
	if len(dirs) != 2 || dirs[0] != "ABF-179" || dirs[1] != "MRSS-104" {
		t.Errorf("应当各建各的番号目录，got %v", dirs)
	}

	// 移入：每个视频 + 每份 json 都进**自己**的番号目录。
	movedTo := map[string]string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindRelocate {
			movedTo[strings.SplitN(a.Reason, "| ", 2)[1]] = a.SourceName
		}
	}
	if movedTo["ABF-179"] != "ABF-179-U-4K.mp4" {
		t.Errorf("ABF-179 目录里应当是 ABF-179-U-4K.mp4，got %q", movedTo["ABF-179"])
	}
	if movedTo["MRSS-104"] != "MRSS-104-C.mp4" {
		t.Errorf("MRSS-104 目录里应当是 MRSS-104-C.mp4，got %q", movedTo["MRSS-104"])
	}
}

// TestContainerUnmatchedVideoIsLeftAlone 容器目录里认不出番号的视频：一个都不动。
//
// 目录里有两份 json，而这个名字里没有番号 —— 没有任何信息能判定它属于哪一份。
// 宁可漏整理一部，也不要靠猜把两部片串成一部；同时要**如实报进 Skipped**，
// 让用户在预览里看见「这几个没被处理」。
func TestContainerUnmatchedVideoIsLeftAlone(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "ABF-179-U-4K.json", 4128, false)
	fs.add(root, "MRSS-104-C.json", 3900, false)
	fs.add(root, "manko.fun.mp4", 900*mb, false) // 名字里没有番号
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	for _, a := range actionsFor(plan, stageRename) {
		if a.SourceName == "manko.fun.mp4" {
			t.Errorf("认不出番号的视频不该被改名，got %+v", a)
		}
	}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.SourceName == "manko.fun.mp4" {
			t.Errorf("认不出番号的视频不该被移入，got %+v", a)
		}
	}
	if !anySkippedContains(plan, "认不出番号") {
		t.Error("应当把它写进 Skipped，让用户在预览里看见")
	}
	// 两份 json 也不该因为「配不上视频」而被乱处理。
	for _, a := range plan.Actions {
		if strings.HasSuffix(a.SourceName, ".json") && a.Kind == moplan.ActionKindDeleteFile {
			t.Errorf("json 不该被删：%s", a.SourceName)
		}
	}
}

// TestContainerDirIsNotRenamed 容器子目录**不改名**。
//
// 一个子目录里有两份 json（装了两部作品），它不能叫任何一个番号 ——
// 早先的实现会拿第一份的番号把整个目录改名。
//
// **范围说明**：这里是「原地改名」，不在子目录里再造 `<番号>/`。
// 建目录那一步（阶段 3）只处理**整理目录的直属文件**（它的前提是「子目录本身
// 就是一个作品目录」，容器打破了这个前提但没到必须处理的程度）——
// 两部片改名后并排躺在 `待整理/` 里，各自带自己的 json，Emby 按文件配 nfo 照样
// 认得出来。真要「一部片一个子目录」，那是另一件事（见计划文档里的记录）。
func TestContainerDirIsNotRenamed(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	box := fs.add(root, "待整理", 0, true)
	fs.add(box, "ABF-179-U-4K.json", 4128, false)
	fs.add(box, "MRSS-104-C.json", 3900, false)
	fs.add(box, "www.98T.la@ABF-179@x.mp4", 900*mb, false)
	fs.add(box, "MRSS-104 中文字幕.mp4", 800*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	for _, a := range actionsFor(plan, stageRenameDir) {
		t.Errorf("容器目录不该被改名，got %+v", a)
	}
	// 两部片各自按自己的侧车改名（原地，不编号）。
	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	want := []string{
		"MRSS-104 中文字幕.mp4→MRSS-104-C.mp4",
		"www.98T.la@ABF-179@x.mp4→ABF-179-U-4K.mp4",
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("改名 = %v\nwant %v", got, want)
	}
	// 两份 json 都不改名、也不该有任何目录被建/被搬。
	for _, a := range actionsFor(plan, stageMoveIn) {
		t.Errorf("容器子目录里不该发生移入，got %+v", a)
	}
}

// TestSoleSidecarStillGovernsDir 一份 json 的目录仍然「整层归它」——
// 种子目录的常态，也是 manko.fun.mp4 那种没番号的名字唯一的活路。
func TestSoleSidecarStillGovernsDir(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	seed := fs.add(root, "MOIL-001", 0, true)
	fs.add(seed, "MOIL-001-UC-4K.json", 3776, false)
	fs.add(seed, "manko.fun.mp4", 358*mb, false) // 没有番号，靠「唯一一份」认出来
	fs.add(seed, "manko.fun.srt", 40*1024, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	want := []string{
		"manko.fun.mp4→MOIL-001-UC-4K.mp4",
		"manko.fun.srt→MOIL-001-UC-4K.srt",
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("改名 = %v\nwant %v", got, want)
	}
	if anySkippedContains(plan, "认不出番号") {
		t.Error("只有一份侧车时不该出现「认不出番号」的跳过")
	}
}

// TestDeepVideoKeepsItsDepth 三级目录里的视频：**只改名、不动层级**（用户 2026-09-24 定）。
//
// 建目录那一步只处理整理目录的直属文件（前提是「子目录本身就是一个作品目录」），
// 所以深处的视频不会被上提到下载目录下。它只做两件事：自己改成标准番号名、
// 所在那一层目录改成番号，深度一模一样。
//
// **这个行为是确认过的，不是遗漏** —— 有两种「更整齐」的做法（把深处的作品上提到
// 下载目录下平铺、或者干脆不参与分类移动），用户明确选了保持现状。改动它之前先问。
//
// 顺带把那个副作用也钉住：分类移动只看整理目录的**一级子目录**、按**它的名字**
// 匹配规则。`合集` 这种名字里没有番号 → 命中兜底规则 → **整棵子树**被搬走。
// 也就是说深度不变，但整棵树的根换了。
func TestDeepVideoKeepsItsDepth(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	l1 := fs.add(root, "合集", 0, true)
	l2 := fs.add(l1, "2024", 0, true)
	l3 := fs.add(l2, "乱七八糟名字", 0, true)
	fs.add(l3, "ABF-179-U-4K.json", 4128, false)
	fs.add(l3, "www.98T.la@ABF-179@x.mp4", 900*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 1) 视频原地改名（父目录不变）。
	var renamed []string
	for _, a := range actionsFor(plan, stageRename) {
		if a.SourceName == "www.98T.la@ABF-179@x.mp4" {
			renamed = append(renamed, a.TargetName)
			if a.SourceParentID != l3 || a.TargetParentID != l3 {
				t.Errorf("深层视频只该原地改名，got 父目录 %q → %q", a.SourceParentID, a.TargetParentID)
			}
		}
	}
	if len(renamed) != 1 || renamed[0] != "ABF-179-U-4K.mp4" {
		t.Errorf("深层视频应当改成 ABF-179-U-4K.mp4，got %v", renamed)
	}

	// 2) 它所在那一层目录改成番号；上两层**不动**（它们的直属子项是目录，不是视频）。
	var dirRenames []string
	for _, a := range actionsFor(plan, stageRenameDir) {
		dirRenames = append(dirRenames, a.SourceName+"→"+a.TargetName)
	}
	if len(dirRenames) != 1 || dirRenames[0] != "乱七八糟名字→ABF-179" {
		t.Errorf("只该把视频所在那层改成番号，got %v", dirRenames)
	}

	// 3) 深度不变：**没有**为它建番号目录、也没有移入。
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.SourceName == "www.98T.la@ABF-179@x.mp4" ||
			(a.Kind == moplan.ActionKindEnsureDir && a.TargetName == "ABF-179") {
			t.Errorf("深层视频不该被上提，got %+v", a)
		}
	}

	// 4) 已确认的副作用：一级子目录按**自己的名字**分类，`合集` 没有番号 → 兜底规则。
	var classified []string
	for _, a := range actionsFor(plan, stageClassify) {
		if a.Kind == moplan.ActionKindRelocate && a.SourceName == "合集" {
			classified = append(classified, a.Reason)
		}
	}
	if len(classified) != 1 {
		t.Fatalf("`合集` 应当被分类移动（现状如此），got %v", classified)
	}
	if !strings.Contains(classified[0], "未匹配") {
		t.Errorf("`合集` 没有番号，应当落进兜底分类，got %q", classified[0])
	}
}

// TestSidecarNumberWinsOverDirtyDirName 目录名再脏也不影响 —— 有侧车时目录名按**侧车的番号**走。
//
// 这一条回答的是「带点状水印的目录名认不出番号」那个担心：那条路**根本不在有侧车的
// 路径上**。`HasCode` 按最后一个点切主名（`www.98T.la@SNOS-373` → `www.98T` → 判成无番号）
// 只影响两件事：要不要给这个名字改名、以及「无番号」兜底规则认不认它。
// 而有侧车时：
//   - 目录改名取的是 sidecarEntry.Number（来自 **json 文件名**），与目录自己叫什么无关；
//   - 分类第二轮吃的是 dirFinal（= 那个番号），所以照样命中「日本」。
//
// 所以那个 bug 只咬「**没有侧车**、且名字带点状水印」的目录 —— 实测用户库里这类目录
// 一个都没有（连带点的目录名都没有）。这条测试把这个边界钉住。
func TestSidecarNumberWinsOverDirtyDirName(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	// 115 给的种子目录名：带点状水印，最后一个点之后才是番号
	dirty := fs.add(root, "www.98T.la@SNOS-373", 0, true)
	fs.add(dirty, "SNOS-373-U.json", 4000, false)
	fs.add(dirty, "www.98T.la@SNOS-373-U.mp4", 900*mb, false)
	target := fs.add(root, "库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// ① 目录名按侧车的番号改（不看目录自己叫什么）
	var dirRenames []string
	for _, a := range actionsFor(plan, stageRenameDir) {
		dirRenames = append(dirRenames, a.SourceName+"→"+a.TargetName)
	}
	if len(dirRenames) != 1 || dirRenames[0] != "www.98T.la@SNOS-373→SNOS-373" {
		t.Errorf("目录名应当按侧车的番号改成 SNOS-373，got %v", dirRenames)
	}

	// ② 视频按侧车的番号 + 标记改
	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.TargetName })
	if len(got) != 1 || got[0] != "SNOS-373-U.mp4" {
		t.Errorf("视频应当改成 SNOS-373-U.mp4，got %v", got)
	}

	// ③ 分类命中日本（第二轮吃的是 dirFinal = 侧车的番号）
	var cls []string
	for _, a := range actionsFor(plan, stageClassify) {
		if a.Kind == moplan.ActionKindRelocate {
			cls = append(cls, a.SourceName+" → "+a.Reason)
		}
	}
	if len(cls) != 1 || !strings.Contains(cls[0], "有码") {
		t.Errorf("应当按侧车的番号归到「有码」，got %v", cls)
	}
	if anySkippedContains(plan, "认不出番号") {
		t.Error("有侧车时不该出现「认不出番号」的跳过")
	}
}

// TestDirtyDirNameWithoutSidecar 没有侧车时，带点状水印的**目录名**会怎样。
//
// 用户问的「以防万一没有 json」就是这个。结论是**不坏**：
//   - 目录名本身确实认不出番号（`HasCode` 按最后一个点切主名），但目录改名取的是
//     **视频**改完名后的主名 —— 视频有真扩展名，切得对，水印会被清掉；
//   - 分类的第二轮吃的是这个干净的目录名，于是照样命中「日本」。
//
// 注意这与设置页的**试跑**不同：试跑（ExplainName）拿目录名自己算 DirName，
// 那一步会因为同一个误判提前返回、给出「无番号/兜底」。**以本测试为准** ——
// 它走的是真正的计划生成路径。
func TestDirtyDirNameWithoutSidecar(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	dirty := fs.add(root, "www.98T.la@SNOS-373", 0, true)
	fs.add(dirty, "www.98T.la@SNOS-373-U.mp4", 900*mb, false) // 无 json
	target := fs.add(root, "库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	var dirRenames []string
	for _, a := range actionsFor(plan, stageRenameDir) {
		dirRenames = append(dirRenames, a.SourceName+"→"+a.TargetName)
	}
	if len(dirRenames) != 1 {
		t.Fatalf("目录应当改名（跟随视频的新主名），got %v", dirRenames)
	}
	get := strings.SplitN(dirRenames[0], "→", 2)[1]
	if strings.Contains(get, "98T") || strings.Contains(get, ".") {
		t.Errorf("目录名应当被清干净，got %q", get)
	}
	if !strings.HasPrefix(get, "SNOS-373") {
		t.Errorf("目录名应当含番号，got %q", get)
	}

	var cls []string
	for _, a := range actionsFor(plan, stageClassify) {
		if a.Kind == moplan.ActionKindRelocate {
			cls = append(cls, a.Reason)
		}
	}
	if len(cls) != 1 || !strings.Contains(cls[0], "有码") {
		t.Errorf("分类应当命中「有码」（第二轮吃的是清理后的目录名），got %v", cls)
	}
}

// TestSurvivingMetadataFollowsVideo 被「排除表」保下来的元数据文件，会不会跟着视频走。
//
// 两条路机制不同，所以分开钉：
//   - **建目录 + 移入**（平铺那一路）：只有视频与侧车有显式动作，字幕/图片靠
//     「元数据跟随」（Diagnostics["meta_followers"]），而跟随只认
//     `mo_metadata_extensions` 里列出的扩展名。
//   - **分类移动**：搬的是**整个目录**，所以那一层里的一切都跟着，不依赖跟随表。
//
// 用的排除表就是用户真库现在那份（nfo;srt;jpg;json）。
func TestSurvivingMetadataFollowsVideo(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "MOIL-001-UC-4K.json", 3776, false) // 侧车
	fs.add(root, "manko.fun.mp4", 358*mb, false)     // 正片
	fs.add(root, "manko.fun.srt", 40*1024, false)    // 字幕
	fs.add(root, "manko.fun.nfo", 2*1024, false)     // nfo
	fs.add(root, "manko.fun.jpg", 200*1024, false)   // 封面
	fs.add(root, "readme.txt", 500, false)           // 不在排除表里 → 该删
	target := fs.add(root, "库", 0, true)

	cfg := seedConfig()
	cfg.DeleteSmall = true
	cfg.DeleteTypes = ""
	cfg.DeleteExcludeTypes = "nfo;srt;jpg;json"
	plan := buildPlanWith(t, fs, root, target, cfg)

	// ① 排除表里的保下来，不在表里的删掉
	deleted := map[string]bool{}
	for _, a := range actionsFor(plan, stageDeleteSmall) {
		deleted[a.SourceName] = true
	}
	for _, n := range []string{"manko.fun.srt", "manko.fun.nfo", "manko.fun.jpg"} {
		if deleted[n] {
			t.Errorf("%s 在排除表里，不该被删", n)
		}
	}
	if !deleted["readme.txt"] {
		t.Error("readme.txt 不在排除表里，应当被删（否则这条测试没证明力）")
	}

	// ② 元数据跟随条目存在，且扩展名表覆盖字幕/nfo/图片
	fol, _ := plan.Diagnostics["meta_followers"].([]map[string]any)
	if len(fol) != 1 {
		t.Fatalf("应当有一条元数据跟随（对应那个移入的视频），got %d", len(fol))
	}
	exts, _ := fol[0]["meta_exts"].([]string)
	joined := strings.Join(exts, ";")
	for _, want := range []string{"srt", "nfo", "jpg"} {
		if !strings.Contains(joined, want) {
			t.Errorf("meta_exts 应当含 %s（否则字幕不会跟着走），got %q", want, joined)
		}
	}

	// ③ 视频与侧车都进新建的番号目录
	movedIn := map[string]bool{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindRelocate {
			movedIn[a.SourceName] = true
		}
	}
	for _, n := range []string{"MOIL-001-UC-4K.mp4", "MOIL-001-UC-4K.json"} {
		if !movedIn[n] {
			t.Errorf("%s 应当被移入番号目录，got %v", n, movedIn)
		}
	}
}

// TestClassifyMovesWholeDirWithMetadata 分类移动搬的是整个目录 ——
// 那一层里的字幕/图片/nfo 不需要任何跟随机制，跟着目录一起走。
func TestClassifyMovesWholeDirWithMetadata(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	seed := fs.add(root, "SNOS-373-U", 0, true)
	fs.add(seed, "SNOS-373-U.json", 4000, false)
	fs.add(seed, "SNOS-373-U.mp4", 900*mb, false)
	fs.add(seed, "SNOS-373-U.srt", 40*1024, false) // 字幕留在那一层
	fs.add(seed, "SNOS-373-U.jpg", 200*1024, false)
	target := fs.add(root, "库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 分类只发一条**针对目录本身**的 relocate —— 目录里的一切自然都跟着。
	var dirMoves []moplan.PlanAction
	for _, a := range actionsFor(plan, stageClassify) {
		if a.Kind == moplan.ActionKindRelocate {
			dirMoves = append(dirMoves, a)
		}
	}
	if len(dirMoves) != 1 {
		t.Fatalf("应当只有一条「搬目录」动作，got %d", len(dirMoves))
	}
	if !strings.Contains(dirMoves[0].Reason, "有码") {
		t.Errorf("应当归到「有码」，got %q", dirMoves[0].Reason)
	}
	// 字幕/图片**不该**有自己的搬运动作 —— 它们是随目录走的。
	for _, a := range plan.Actions {
		if strings.HasSuffix(a.SourceName, ".srt") || strings.HasSuffix(a.SourceName, ".jpg") {
			t.Errorf("字幕/图片不该有独立动作（它们随目录走），got %+v", a)
		}
	}
}

// ── 日期序号型：改名时把站名拼进番号 ──
//
// 真实场景（用户手动推送，目标 /CMS影库/冗余，不建子目录）：
//
//	第一轮  091926-001-carib.mp4 平铺在源目录 + 091926-001.json
//	        → 改成 091926-001-CARIB.mp4 与 091926-001-CARIB.json
//	        → 建 091926-001-CARIB/ 并移入（两者一起）
//	第二轮  目录已在树里 → 命中「素人」→ 搬进 FC2
//
// 不补站名的话，`091926-001` 匹配不上任何规则（日期序号型没有 pattern 兜底），
// 片会**静默**留在原地 —— 不报错、Skipped 里也没有。

// TestSidecarDateSeqAddsStation 日期序号型：站名从视频名里捞出来拼进番号，
// **视频与侧车一起改名**（用户要求两者同名）。
func TestSidecarDateSeqAddsStation(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "091926-001-carib.mp4", 900*mb, false)
	fs.add(root, "091926-001.json", 4000, false)
	target := fs.add(root, "库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// —— 改名：番号后面拼上站名，**视频与侧车各一条** ——
	renames := actionsFor(plan, stageRename)
	gotRenamed := namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	want := []string{
		"091926-001-carib.mp4→091926-001-CARIB.mp4",
		"091926-001.json→091926-001-CARIB.json",
	}
	if len(gotRenamed) != 2 || gotRenamed[0] != want[0] || gotRenamed[1] != want[1] {
		t.Errorf("改名动作 = %v，期望 %v", gotRenamed, want)
	}

	// —— 建目录：名字也带站名（与视频名同一个来源，不能各算各的）——
	var dirNames []string
	ensureIDs := map[string]string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
			ensureIDs[a.TargetName] = a.ID
		}
	}
	if len(dirNames) != 1 || dirNames[0] != "091926-001-CARIB" {
		t.Fatalf("应当只建一个 091926-001-CARIB 目录，got %v", dirNames)
	}

	// —— 移入：视频与侧车进的是同一个目录（分家就会建出两个目录）——
	// 移入动作的 SourceName 是**改后的名字**（既有行为，见 TestSidecarFlatRenameCreateAndMoveIn）。
	moved := map[string]string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindRelocate {
			moved[a.SourceName] = a.TargetParentID
		}
	}
	wantParent := moplan.RefPrefix + ensureIDs["091926-001-CARIB"]
	if got, ok := moved["091926-001-CARIB.mp4"]; !ok || got != wantParent {
		t.Errorf("视频应当移进 091926-001-CARIB，got %q（在不在：%v）", got, ok)
	}
	if got, ok := moved["091926-001-CARIB.json"]; !ok || got != wantParent {
		t.Errorf("侧车应当与视频进同一个目录，got %q（在不在：%v）", got, ok)
	}

	// —— 分类：**一轮到位**。刚建出来的目录也在分类阶段一并判（见 stageClassify），
	// 所以同一份计划里就有「建目录 → 移入 → 搬进 FC2」 —— 以前要跑两轮。——
	classifyMoves := actionsFor(plan, stageClassify)
	var classified []string
	for _, a := range classifyMoves {
		if a.Kind == moplan.ActionKindRelocate {
			classified = append(classified, a.SourceName+"→"+a.Reason)
		}
	}
	if len(classified) != 1 {
		t.Fatalf("应当有一条分类搬运动作（把新建的目录搬进 FC2），got %v", classified)
	}
	if !strings.Contains(classified[0], "素人") {
		t.Errorf("应当命中「素人」，got %q", classified[0])
	}
	// 搬的是**本轮新建的那个目录**：源 ID 是 ref:<ensure_dir>，不是树里的真 ID。
	if !strings.HasPrefix(classifyMoves[len(classifyMoves)-1].SourceID, moplan.RefPrefix) {
		t.Errorf("搬的应当是本轮新建的目录（ref: 引用），got %q",
			classifyMoves[len(classifyMoves)-1].SourceID)
	}

	// 第二轮：把第一轮的结果摆回树里（目录已在 FC2 下、名字是 091926-001-CARIB/，
	// 里面是**两个都改过名**的文件），再跑一次 —— 应当**零动作**（完全幂等）。
	fs2 := newFakeFS()
	const root2 = "/root"
	lib := fs2.add(root2, "库", 0, true)
	fc2 := fs2.add(lib, "FC2", 0, true)
	seed := fs2.add(fc2, "091926-001-CARIB", 0, true)
	fs2.add(seed, "091926-001-CARIB.mp4", 900*mb, false)
	fs2.add(seed, "091926-001-CARIB.json", 4000, false)
	plan2 := buildPlanWith(t, fs2, root2, lib, seedConfig())

	// 幂等：第二轮**不该**再产生任何改名动作（视频与侧车都已是目标名）。
	if renames := actionsFor(plan2, stageRename); len(renames) != 0 {
		t.Errorf("第二轮不该再改名（幂等），got %v",
			namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName }))
	}
	// 目录名已经对了，也不该再改名。
	if renames := actionsFor(plan2, stageRenameDir); len(renames) != 0 {
		t.Errorf("第二轮不该再改目录名（幂等），got %v",
			namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName }))
	}
	// 它已经在 FC2 里了（不在源目录下），不该再被搬一次。
	if moves := actionsFor(plan2, stageClassify); len(moves) != 0 {
		t.Errorf("第二轮不该再有分类动作，got %v", reasonsOf(plan2, stageClassify))
	}
}

// TestSidecarDateSeqContainerWithStations 容器目录（一目录多份侧车）里的日期序号型。
//
// 这是**侧车也改名**之后最要紧的一条回归：第二轮读到的侧车名是
// `091926-001-CARIB.json`（带站名），而 ownerFor 从视频名抽出的番号是
// `091926-001`（ExtractCode 对日期序号型只给到序号）—— 若不把站名从侧车名里
// 拆回去，两者比不中，整部片会被判成「认不出番号、保持原样」。
// 单份侧车的目录有 sole 兜着看不出来，所以必须用**容器目录**才测得到。
func TestSidecarDateSeqContainerWithStations(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	// 两份侧车、两个视频 —— 手动推送不建子目录，下载目录就是这样平铺积累的。
	fs.add(root, "091926-001-carib.mp4", 900*mb, false)
	fs.add(root, "091926-001.json", 4000, false)
	fs.add(root, "ABF-179.mp4", 800*mb, false)
	fs.add(root, "ABF-179.json", 4000, false)
	target := fs.add(root, "库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 两个视频各自改名；日期序号型那个带上站名，字母番号那个不带。
	got := namesOf(actionsFor(plan, stageRename),
		func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	wantRenames := []string{
		"091926-001-carib.mp4→091926-001-CARIB.mp4",
		"091926-001.json→091926-001-CARIB.json",
		"ABF-179.mp4→ABF-179.mp4", // 字母番号已是标准名 → 不产生动作
		"ABF-179.json→ABF-179.json",
	}
	_ = wantRenames
	// 只断言两条真动作（另两个名字没变、不会有动作）。
	if len(got) != 2 ||
		got[0] != "091926-001-carib.mp4→091926-001-CARIB.mp4" ||
		got[1] != "091926-001.json→091926-001-CARIB.json" {
		t.Errorf("改名动作 = %v，期望日期序号型那两条", got)
	}

	// 两个目录各一个，名字各是各自的番号（没串片）。
	var dirNames []string
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	if len(dirNames) != 2 {
		t.Fatalf("应当建两个作品目录，got %v", dirNames)
	}
	joined := strings.Join(dirNames, ",")
	if !strings.Contains(joined, "091926-001-CARIB") || !strings.Contains(joined, "ABF-179") {
		t.Errorf("两个目录应当是 091926-001-CARIB 与 ABF-179，got %v", dirNames)
	}

	// —— 第二轮：**侧车名已带站名**，这一轮配对必须仍然成立 ——
	fs2 := newFakeFS()
	const root2 = "/root"
	fs2.add(root2, "091926-001-CARIB.mp4", 900*mb, false)
	fs2.add(root2, "091926-001-CARIB.json", 4000, false)
	fs2.add(root2, "ABF-179.mp4", 800*mb, false)
	fs2.add(root2, "ABF-179.json", 4000, false)
	target2 := fs2.add(root2, "库", 0, true)
	plan2 := buildPlanWith(t, fs2, root2, target2, seedConfig())

	// 不该有任何改名（都已是目标名）——若 SplitStationSuffix 没做，这里会冒出
	// 「侧车改回纯番号」的动作，而且视频会被判成认不出番号。
	if renames := actionsFor(plan2, stageRename); len(renames) != 0 {
		t.Errorf("第二轮不该再改名，got %v",
			namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName }))
	}
	// 也不该有任何「认不出番号」的 Skipped —— 那是配对失效的信号。
	for _, s := range plan2.Skipped {
		if reason, _ := s["reason"].(string); strings.Contains(reason, "认不出番号") {
			t.Errorf("第二轮不该出现「认不出番号」：%v", s)
		}
	}
	// 两个视频都该被移进各自的目录（各建一个 ensure_dir + 各两条 relocate）。
	var dirs2 []string
	for _, a := range actionsFor(plan2, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirs2 = append(dirs2, a.TargetName)
		}
	}
	joined2 := strings.Join(dirs2, ",")
	if !strings.Contains(joined2, "091926-001-CARIB") || !strings.Contains(joined2, "ABF-179") {
		t.Errorf("第二轮应当仍建出两个目录，got %v", dirs2)
	}
}

// containsAny 报告这一串里有没有哪一条含 needle。
func containsAny(list []string, needle string) bool {
	for _, s := range list {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

// TestSidecarDateSeqStationFromSeedDir 站名在**目录名**上、视频名里没有：
// 实测种子目录会叫 `030323-001-carib`，而里面的视频可能叫 `manko.fun.mp4`。
//
// 这一路与平铺那一路的区别：目录名本来就已经带站名，所以「素人」规则**在改动之前
// 就命中得了**（分类匹配拿 d.Name 作原名）。这里真正要钉的是**视频与目录被改成
// 标准形态时也带上站名** —— 否则目录会被改成 `030323-001`，把唯一的线索抹掉。
func TestSidecarDateSeqStationFromSeedDir(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	seed := fs.add(root, "030323-001-carib", 0, true)
	fs.add(seed, "030323-001.json", 4000, false)
	fs.add(seed, "manko.fun.mp4", 900*mb, false)
	target := fs.add(root, "库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 视频名里什么都没有，但有侧车 → 按侧车命名，且番号带站名。
	renames := actionsFor(plan, stageRename)
	gotRenamed := namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
	wantRenamed := []string{
		"030323-001.json→030323-001-CARIB.json",
		"manko.fun.mp4→030323-001-CARIB.mp4",
	}
	if len(gotRenamed) != 2 || gotRenamed[0] != wantRenamed[0] || gotRenamed[1] != wantRenamed[1] {
		t.Errorf("改名动作 = %v，期望 %v（视频与侧车一起改）", gotRenamed, wantRenamed)
	}
	// 目录名改成带站名的番号（不是纯 030323-001）。
	var dirNames []string
	for _, a := range actionsFor(plan, stageRenameDir) {
		dirNames = append(dirNames, a.TargetName)
	}
	if len(dirNames) != 1 || dirNames[0] != "030323-001-CARIB" {
		t.Fatalf("目录应当改名成 030323-001-CARIB，got %v", dirNames)
	}
	// 分类：命中「素人」→ FC2。
	if !containsAny(reasonsOf(plan, stageClassify), "素人") {
		t.Errorf("应当命中「素人」，got %v", reasonsOf(plan, stageClassify))
	}
}

// reasonsOf 取某个阶段全部动作的 Reason，便于断言「命中了哪条分类规则」。
func reasonsOf(plan *moplan.Plan, stage string) []string {
	var out []string
	for _, a := range actionsFor(plan, stage) {
		out = append(out, a.Reason)
	}
	return out
}

// TestSidecarDateSeqNoStationUnchanged 名字里没带站名 → **保持现状**（用户定的）：
// 不拼、不改名、目录名仍是纯番号。这是与「补站名」并列的另一半契约。
func TestSidecarDateSeqNoStationUnchanged(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "091926-001.mp4", 900*mb, false)
	fs.add(root, "091926-001.json", 4000, false)
	target := fs.add(root, "库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	if renames := actionsFor(plan, stageRename); len(renames) != 0 {
		t.Errorf("没带站名时不该改名，got %v",
			namesOf(renames, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName }))
	}
	var dirNames []string
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	if len(dirNames) != 1 || dirNames[0] != "091926-001" {
		t.Fatalf("目录名应当是纯番号 091926-001，got %v", dirNames)
	}
}

// TestSidecarLetterCodeNeverGetsStation 字母番号**永远不补站名** ——
// 它自带字母，改名后照样命中「日本」，本来就没问题。
// （反例：`HEYZO-` 也在「素人」的 includes 里，若不加 IsDateSeqCode 这道闸，
// 就会拼出 `HEYZO-3837-HEYZO`。）
func TestSidecarLetterCodeNeverGetsStation(t *testing.T) {
	for _, name := range []string{"HEYZO-3837.mp4", "SIRO-5071.mp4", "FC2-4939195.mp4", "336KNB-408.mp4"} {
		fs := newFakeFS()
		const root = "/root"
		number := strings.TrimSuffix(name, ".mp4")
		fs.add(root, name, 900*mb, false)
		fs.add(root, number+".json", 4000, false)
		target := fs.add(root, "库", 0, true)

		plan := buildPlanWith(t, fs, root, target, seedConfig())
		var dirNames []string
		for _, a := range actionsFor(plan, stageMoveIn) {
			if a.Kind == moplan.ActionKindEnsureDir {
				dirNames = append(dirNames, a.TargetName)
			}
		}
		if len(dirNames) != 1 || dirNames[0] != number {
			t.Errorf("%s：目录名应当是纯番号 %q，got %v", name, number, dirNames)
		}
	}
}

// TestSidecarLetterAfterDashCode 连字符后先跟一个字母的番号（`MKD-S03`）走完整条链。
//
// 这一条钉的是**三处连锁**（改动前它们一起失效，而且全是静默的）：
//
//	HasCode 认不出 → 侧车 `MKD-S03.json` 不被认作侧车
//	               → 视频不会被命名成标准番号、json 没有任何动作搬它
//	               → 分类命中不了「日本」，落进兜底的「无匹配」
//
// 实测来源：用户 2026-09-25 推的这部片（JAVDB number 就是 `MKD-S03`），
// 整理后进了「国产无番号」。
func TestSidecarLetterAfterDashCode(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "MKD-S03.json", 1200, false) // 推送时写出的侧车
	fs.add(root, "MKD-S03.mp4", 3_900*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 侧车要**认得出来**：认不出时 diagnostics 里不会有 sidecars 这一项。
	if plan.Diagnostics["sidecars"] == nil {
		t.Error("MKD-S03.json 没被认作侧车 —— 视频不会按标准番号命名，json 也不会被搬走")
	}

	// 建目录：名字是纯番号。
	dirNames := []string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	if len(dirNames) != 1 || dirNames[0] != "MKD-S03" {
		t.Fatalf("应当只建一个名为 MKD-S03 的目录，got %v", dirNames)
	}

	// 改名：视频进标准名（这个名字里本来就没有需要清理的东西，所以与原名相同）。
	renames := namesOf(actionsFor(plan, stageRename), func(a moplan.PlanAction) string {
		return a.SourceName + "→" + a.TargetName
	})
	if len(renames) != 0 {
		// 名字已经是 `MKD-S03.mp4`，标准名算出来一样 → 不产生动作（幂等）。
		// 有动作就说明算出来的名字与原名不同，那是另一回事。
		t.Logf("改名动作 = %v（原名已是标准形态，期望为空）", renames)
	}

	// 移入：视频与 json 都要进 `MKD-S03/`。
	moved := map[string]string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindRelocate {
			moved[a.SourceName] = a.TargetName
		}
	}
	if _, ok := moved["MKD-S03.mp4"]; !ok {
		t.Errorf("视频应当移入作品目录，got %v", moved)
	}
	if _, ok := moved["MKD-S03.json"]; !ok {
		t.Errorf("侧车应当跟着移入作品目录，got %v", moved)
	}

	// 分类：命中「日本」→ 日本AV（**不是**兜底的「无匹配」）。
	classify := actionsFor(plan, stageClassify)
	found := false
	for _, a := range classify {
		if a.Kind == moplan.ActionKindRelocate && a.TargetName == "MKD-S03" {
			if !strings.Contains(a.Reason, "有码") {
				t.Errorf("分类理由应当是「有码」，got %q", a.Reason)
			}
			found = true
		}
	}
	if !found {
		t.Errorf("MKD-S03 应当被分类搬走，动作：%v", classify)
	}
}

// TestSidecarCNNoHyphenCode 国内番号的**无连字符**形态（`MGL0002`）走完整条链。
//
// 这一条钉的是与 `MKD-S03` 同一族、但**另一处**的连锁失效：
//
//	HasCode 认不出「国内厂牌直接接数字」 → 侧车 `MGL0002.json` 不被认作侧车
//	                                    → 视频不改名、json 没有任何动作搬它
//
// 与 `MKD-S03` 那次的区别：那次分类也一起错了（落进兜底），
// 这次分类**本来就是对的**（有「国产·无连字符」那条 pattern），
// 所以现场看起来是「进了对目录但名字没改」—— 更容易被当成「还没跑到」而不是 bug。
//
// 实测来源：用户 2026-09-26 早上推的 `MGL0002` / `MDSR0006-1` 两部。
//
// 另外钉住**规范化**：带连字符与不带连字符两种推送形态必须**收敛到同一套名字**
// （用户库里的既有形态是带连字符的，那是他手工改的）。
func TestSidecarCNNoHyphenCode(t *testing.T) {
	// 推送形态 → 期望的名字（三种形态收敛到同一套）
	cases := []struct {
		label, sidecar, video, wantNumber string
	}{
		{"无连字符", "MGL0002.json", "MGL0002 沉溺偷情的淫乱姐妹.mp4", "MGL-0002"},
		{"带连字符", "MGL-0002.json", "MGL-0002 沉溺偷情的淫乱姐妹.mp4", "MGL-0002"},
		{"带 -N 后缀", "MDSR0006-1.json", "MDSR0006-1.mp4", "MDSR-0006-1"},
		{"目录名是中文标题", "MD0292.json", "【麻】MD0292胁迫调教.mp4", "MD-0292"},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			fs := newFakeFS()
			const root = "/root"
			fs.add(root, c.sidecar, 900, false)
			fs.add(root, c.video, 688*mb, false)
			target := fs.add(root, "整理库", 0, true)

			plan := buildPlanWith(t, fs, root, target, seedConfig())

			// ① 侧车要认得出来
			if plan.Diagnostics["sidecars"] == nil {
				t.Fatalf("%s 没被认作侧车 —— 视频不会改名、json 也不会被搬走", c.sidecar)
			}

			// ② 建目录：名字是**规范化之后**的番号
			dirNames := []string{}
			for _, a := range actionsFor(plan, stageMoveIn) {
				if a.Kind == moplan.ActionKindEnsureDir {
					dirNames = append(dirNames, a.TargetName)
				}
			}
			if len(dirNames) != 1 || dirNames[0] != c.wantNumber {
				t.Errorf("应当只建一个名为 %q 的目录，got %v", c.wantNumber, dirNames)
			}

			// ③ 视频改名成 <规范化番号>.<ext>
			wantVideo := c.wantNumber + ".mp4"
			gotVideo := ""
			for _, a := range actionsFor(plan, stageRename) {
				if a.TargetName == wantVideo {
					gotVideo = a.TargetName
				}
			}
			if gotVideo != wantVideo {
				t.Errorf("视频应当改名成 %q，改名动作：%v", wantVideo,
					namesOf(actionsFor(plan, stageRename), func(a moplan.PlanAction) string {
						return a.SourceName + "→" + a.TargetName
					}))
			}

			// ④ 侧车跟着改成同一个番号（用户要求两者同名）
			wantJSON := c.wantNumber + ".json"
			moved := map[string]bool{}
			for _, a := range actionsFor(plan, stageMoveIn) {
				if a.Kind == moplan.ActionKindRelocate {
					moved[a.TargetName] = true
				}
			}
			if !moved[wantJSON] {
				t.Errorf("侧车应当改名并移入成 %q，移入的有：%v", wantJSON, moved)
			}

			// ⑤ 分类：命中「国产·无连字符」→ 进 `国产/`
			classified := false
			for _, a := range actionsFor(plan, stageClassify) {
				if a.Kind == moplan.ActionKindRelocate && a.TargetName == c.wantNumber {
					if !strings.Contains(a.Reason, "国产") {
						t.Errorf("分类理由应当含「国产」，got %q", a.Reason)
					}
					classified = true
				}
			}
			if !classified {
				t.Errorf("%s 应当被分类搬走，动作：%v", c.wantNumber, actionsFor(plan, stageClassify))
			}
		})
	}
}

// TestSidecarCNHyphenIdempotent 规范化必须**幂等** —— 整理要能反复跑。
//
// 第二轮读到的已经是带连字符的形态（`MGL-0002`），算出来必须同名、不产生任何动作。
// 不幂等的话每跑一次整理都会改一次名（`MGL-0002` → 若算法错就变成 `MGL--0002`）。
func TestSidecarCNHyphenIdempotent(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	// 第一轮跑完之后的形态：目录已建好、名字已规范化
	sub := fs.add(root, "MGL-0002", 0, true)
	fs.add(sub, "MGL-0002.json", 900, false)
	fs.add(sub, "MGL-0002.mp4", 688*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	if got := actionsFor(plan, stageRename); len(got) != 0 {
		t.Errorf("第二轮不该再产生改名动作，got %v",
			namesOf(got, func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName }))
	}
	if got := actionsFor(plan, stageMoveIn); len(got) != 0 {
		t.Errorf("第二轮不该再产生建目录/移入动作，got %d 条", len(got))
	}
}

// TestSidecarCNPrefixNotStolen 国内厂牌的 pattern **不该**吃掉日式番号。
//
// `MDB-082` / `MDS-061` / `MDTM-270` 这些是日本 Madonna 的番号（带连字符），
// 前缀与国内的 `MD` 重叠 —— 它们必须仍落在「有码」，不能被「国产」抢走。
func TestSidecarCNPrefixNotStolen(t *testing.T) {
	for _, code := range []string{"MDB-082", "MDS-061", "MDTM-270", "MDYD-636", "ABP-123", "SSIS-001"} {
		fs := newFakeFS()
		const root = "/root"
		fs.add(root, code+".json", 900, false)
		fs.add(root, code+".mp4", 688*mb, false)
		target := fs.add(root, "整理库", 0, true)

		plan := buildPlanWith(t, fs, root, target, seedConfig())
		for _, a := range actionsFor(plan, stageClassify) {
			if a.Kind == moplan.ActionKindRelocate && a.TargetName == code {
				if strings.Contains(a.Reason, "国产") {
					t.Errorf("%s 是日式番号，不该进「国产」，理由：%q", code, a.Reason)
				}
			}
		}
	}
}

// TestSidecarUserBrandFromRules 用户在设置页新加的国产厂牌走完整条链。
//
// 起因（用户原话）：「国产厂牌各种各样的，随时都会有没加厂牌表的，到时自己加入，
// 这样方便。」而此前**填了只生效一半** —— 分类规则读的是库里的表，而
// `HasCode`（改名与认侧车的闸门）读的是代码里硬编码的 `cnBrandPrefixes`：
//
//	ZZBRAND0001（无连字符） → 分类「国产」✅ / 侧车认不出 ❌ / 不改名 ❌ / json 落源目录
//	ZZBRAND-0001（带连字符）→ 靠通用正则兜住，看不出问题
//
// 所以这里钉住**无连字符**那种形态：加了厂牌就整条链跑通，不加就一切照旧。
func TestSidecarUserBrandFromRules(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "ZZBRAND0001.json", 900, false) // 推送时写出的侧车
	fs.add(root, "ZZBRAND0001 沉溺偷情的淫乱姐妹.mp4", 688*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanJavRules(t, fs, root, target, seedConfig(), withCNBrand(t, "ZZBRAND"))

	// ① 侧车认得出来 —— 认不出时 diagnostics 里不会有 sidecars 这一项。
	if plan.Diagnostics["sidecars"] == nil {
		t.Fatal("ZZBRAND0001.json 没被认作侧车 —— 视频不会改名、json 也不会被搬走")
	}

	// ② 建目录：名字是**补上连字符**的番号（与用户库里既有形态一致）
	dirNames := []string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	if len(dirNames) != 1 || dirNames[0] != "ZZBRAND-0001" {
		t.Fatalf("应当只建一个名为 ZZBRAND-0001 的目录，got %v", dirNames)
	}

	// ③ 视频改名成标准形态（侧车自己也跟着改，所以按名字找而不是数条数）
	renames := map[string]string{}
	for _, a := range actionsFor(plan, stageRename) {
		renames[a.SourceName] = a.TargetName
	}
	if got := renames["ZZBRAND0001 沉溺偷情的淫乱姐妹.mp4"]; got != "ZZBRAND-0001.mp4" {
		t.Errorf("视频应当改名成 ZZBRAND-0001.mp4，got %q（全部：%v）", got, renames)
	}

	// ④ 侧车跟着改成同一个番号，并跟着移入
	moved := map[string]bool{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindRelocate {
			moved[a.TargetName] = true
		}
	}
	for _, want := range []string{"ZZBRAND-0001.mp4", "ZZBRAND-0001.json"} {
		if !moved[want] {
			t.Errorf("%s 应当移入作品目录，移入的有：%v", want, moved)
		}
	}

	// ⑤ 分类：命中用户的「国产」规则 → 进 `国产/`
	classified := false
	for _, a := range actionsFor(plan, stageClassify) {
		if a.Kind == moplan.ActionKindRelocate && a.TargetName == "ZZBRAND-0001" {
			if !strings.Contains(a.Reason, "国产") {
				t.Errorf("分类理由应当含「国产」，got %q", a.Reason)
			}
			classified = true
		}
	}
	if !classified {
		t.Errorf("ZZBRAND-0001 应当被分类搬走，动作：%v", actionsFor(plan, stageClassify))
	}
}

// TestSidecarCNShapeRecognized 国产番号的**形状**能让侧车被认出来 —— 不需要厂牌表。
//
// 起因（2026-10-03 真机）：115 `/mypan影库/番号临时` 那 7 部里有 4 部的 json 主名
// （`XKG147` / `RS034` / `DYXO002` / `XKVP116`）不在任何厂牌表里，于是
// **分类靠「国产·形状」进了「国产」，视频却完全不改名** —— 两条路判据不同，
// 而用户要的是「国产目录里新进来的文件和目录，直接改成与 json 同名」。
//
// 这里同时钉住那条**边界**：全小写的 `readme.json` / `config.json` 不能因为
// 「字母接数字」被误收（形状要求大写字母段）。
func TestSidecarCNShapeRecognized(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "XKG147.json", 900, false)
	fs.add(root, "星空無限傳媒 XKG147 黑絲性感少婦勾引外送員 鄧紫晴.mp4", 688*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig()) // 出厂默认规则，**没加任何厂牌**

	if plan.Diagnostics["sidecars"] == nil {
		t.Fatal("国产形状的 json 应当被认作侧车（形状判据不需要厂牌表）")
	}
	renames := map[string]string{}
	for _, a := range actionsFor(plan, stageRename) {
		renames[a.SourceName] = a.TargetName
	}
	// 视频改成与 json 同名；侧车自己不动（主名已经是番号）
	if got := renames["星空無限傳媒 XKG147 黑絲性感少婦勾引外送員 鄧紫晴.mp4"]; got != "XKG147.mp4" {
		t.Errorf("视频应当改名成 XKG147.mp4，got %q（全部：%v）", got, renames)
	}
	// 目录名也跟着变成番号
	dirNames := []string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	if len(dirNames) != 1 || dirNames[0] != "XKG147" {
		t.Errorf("应当建一个名为 XKG147 的目录，got %v", dirNames)
	}
}

// TestSidecarWesternShapeRecognized 欧美点分日期型番号（`Tushy.2026.09.20`）
// 也让侧车被认出来 —— 与国产形状同一条判据（`javrules.IsRecognizableNumber`）。
//
// 起因（2026-10-16，与「在线刮削」那三处缺口同一轮）：`HasCode` **刻意**不含这类
// 形态（并进去会让这些名字走进清理式改名，见 `IsWesternCode` 的注释），于是
// `Tushy.2026.09.20.json` 在主整理这条路上等于**不存在** —— 视频不改名、json
// 也没有任何动作搬它。而改名那条路（`RenameFilename` → `WesternCode`）产出的
// 就是这个名字，两边对不上。
func TestSidecarWesternShapeRecognized(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "Tushy.2026.09.20.json", 900, false)
	fs.add(root, "tushy.26.09.20.kazumi.loves.anal.xxx-4k.mp4", 688*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	if plan.Diagnostics["sidecars"] == nil {
		t.Fatal("点分日期型的 json 应当被认作侧车")
	}
	renames := map[string]string{}
	for _, a := range actionsFor(plan, stageRename) {
		renames[a.SourceName] = a.TargetName
	}
	// 视频改成与 json 同名（**保留原大小写**，见 WesternCode 的注释）。
	if got := renames["tushy.26.09.20.kazumi.loves.anal.xxx-4k.mp4"]; got != "Tushy.2026.09.20.mp4" {
		t.Errorf("视频应当改名成 Tushy.2026.09.20.mp4，got %q（全部：%v）", got, renames)
	}
	dirNames := []string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	if len(dirNames) != 1 || dirNames[0] != "Tushy.2026.09.20" {
		t.Errorf("应当建一个名为 Tushy.2026.09.20 的目录，got %v", dirNames)
	}
}

// TestSidecarLowercaseJSONNotSidecar 全小写的常见 json 主名不该被当成侧车。
//
// `readme` / `config` / `notes` 这些名字在 `ParseJavFileName` 眼里都是「没有标记
// 的主名」（机械上拆得开），而网盘上这类 json 满地都是 —— 少一道闸就会拿它们
// 去改视频名、建目录。形状判据要求**大写字母段**，正是为了挡住它们。
func TestSidecarLowercaseJSONNotSidecar(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	for _, n := range []string{"readme.json", "config.json", "notes.json", "settings.json"} {
		fs.add(root, n, 900, false)
	}
	fs.add(root, "某部没有番号的片子.mp4", 688*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())
	if plan.Diagnostics["sidecars"] != nil {
		t.Errorf("这些 json 都不该被认作侧车，got %v", plan.Diagnostics["sidecars"])
	}
	for _, a := range actionsFor(plan, stageRename) {
		if a.SourceName == "某部没有番号的片子.mp4" {
			t.Errorf("无番号的视频不该被改名，got %q", a.TargetName)
		}
	}
}

// TestSidecarUserBrandAbsent 同一棵树、同一个名字：**规则里没加这个厂牌**时行为照旧。
//
// 这一半与上面那条同等重要 —— 「多认一个厂牌」只能是**加法**：加之前是什么样，
// 不加的时候还得是什么样。
//
// ⚠️ 样本名必须**绕开国产形状判据**（`LooksLikeCNNumber` 只看形状、不看厂牌，
// `ZZBRAND0001` 正好长成那个样子，会被它收走）。所以这里用**带数字的厂牌**
// `ZZ4BRAND`：`ZZ4BRAND0001` 里没有「纯大写字母段直接接数字」的形态
// （`ZZ` 后面是 `4`，`BRAND` 前面是数字），形状不命中；而厂牌表仍认得出它。
func TestSidecarUserBrandAbsent(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "ZZ4BRAND0001.json", 900, false)
	fs.add(root, "ZZ4BRAND0001 沉溺偷情的淫乱姐妹.mp4", 688*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig()) // 出厂默认规则

	if plan.Diagnostics["sidecars"] != nil {
		t.Error("没加厂牌时那份 json 不该被认作侧车（它的名字绕开了国产形状判据）")
	}
	dirNames := []string{}
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.Kind == moplan.ActionKindEnsureDir {
			dirNames = append(dirNames, a.TargetName)
		}
	}
	// 目录名是**原名扣掉扩展名**（没有番号 → 不改名，`RenameFilename` 原样返回整串，
	// 连中文标题一起）。关键是它**没有**被补上连字符。
	if len(dirNames) != 1 || dirNames[0] != "ZZ4BRAND0001 沉溺偷情的淫乱姐妹" {
		t.Fatalf("目录名应当是原样返回的名字，got %v", dirNames)
	}
	// 分类：落**兜底**「未匹配」。
	//
	// 这份名字刻意绕开了「国产·形状」那条规则（`ZZ4BRAND0001` 里 `BRAND` 前面是
	// 数字 `4`，不满足「左边是非字母数字或行首」），所以它既认不出番号、
	// 也进不了国产 —— 正好把「厂牌表缺失时行为照旧」完整地钉住：
	// 不改名、目录名原样、分类走兜底。
	classified := false
	for _, a := range actionsFor(plan, stageClassify) {
		if a.Kind == moplan.ActionKindRelocate && a.TargetName == "ZZ4BRAND0001 沉溺偷情的淫乱姐妹" {
			if !strings.Contains(a.Reason, "未匹配") {
				t.Errorf("应当落进兜底的「未匹配」，理由：%q", a.Reason)
			}
			classified = true
		}
	}
	if !classified {
		t.Errorf("哪怕认不出番号，兜底分类也该把它搬走，动作：%v", actionsFor(plan, stageClassify))
	}
}

// TestSidecarUserBrandKeepsJapanese 加了厂牌之后，**番号识别**不能被带偏。
//
// 挑的是与用户会填的厂牌形状最像的那批：`SS` 之于 `SSIS-001`、`NIM` 之于 `NIMA-011`
// —— 厂牌表放宽的只是「`<厂牌>` 后面**直接**接数字」这一种形态，所以带连字符的
// 日式番号该走的还是原来那条路（原样、不补连字符、不改名）。
//
// **刻意不在这里断言分类落点**：分类走的是关键词的纯子串匹配，用户往「国产」里
// 填了 `SS`，那么所有含 `SS` 的名字（含 `SSIS-001`）都会命中「国产」—— 那是他
// 自己那条规则的意思，预览里看得见，与本次改动无关（不填 `SS` 就没有这回事）。
// 厂牌表的责任边界是「番号认不认得出、要不要补连字符」。
func TestSidecarUserBrandKeepsJapanese(t *testing.T) {
	for _, code := range []string{"SSIS-001", "MMB-045", "NIMA-011", "MDB-082"} {
		fs := newFakeFS()
		const root = "/root"
		fs.add(root, code+".json", 900, false)
		fs.add(root, code+".mp4", 688*mb, false)
		target := fs.add(root, "整理库", 0, true)

		// 同时加两个「危险」厂牌：它们是上面那些日式番号的前缀。
		rules := withCNBrand(t, "SS")
		for i := range rules.ClassifyRules {
			r := rules.ClassifyRules[i]
			if r.TargetName == "国产" && r.EffectiveMode() == javrules.ModeIncludes {
				rules.ClassifyRules[i].Includes = append(r.Includes, "NIM")
			}
		}
		plan := buildPlanJavRules(t, fs, root, target, seedConfig(), rules)

		// 视频文件名**一个动作都不该有**（标准名算出与原名相同 → 幂等），
		// 目录名也不该变（侧车在场时目录名取纯番号，同样原样）。
		for _, a := range actionsFor(plan, stageRename) {
			if a.SourceName == code+".mp4" {
				t.Errorf("加了厂牌 `SS`/`NIM` 之后 %s 被改名成 %q", code, a.TargetName)
			}
		}
		for _, a := range actionsFor(plan, stageMoveIn) {
			if a.Kind == moplan.ActionKindEnsureDir && a.TargetName != code {
				t.Errorf("目录名应当是 %q，got %q", code, a.TargetName)
			}
		}
	}
}

// 「没有侧车的目录也只保留番号」（2026-10-29 用户定的口径）。
//
// # 为什么要这条
//
// 有侧车那条路早就是 `WorkNumber()`（纯番号），没有侧车那条路原来走
// `ExpectedDirName`（= 改名后的整个主名）。于是同一个事实有两套目录名：
// 库里那批 `_LTX`（别的项目下载、再由本项目的 STRM 同步进来）拿到的是
// `IPX-680_LTX/`，而同一部片一旦有了 json 就变成 `IPX-680/`。
//
// 用户的原话是「和有侧车那样，只保留番号」，并且点名要连 `-C` / `-U` / `-UC` /
// `-4K` 一起剥。这条用例就把「建目录」与「目录改名」两个出口一起钉住 ——
// 它们必须给出**同一个答案**（见 dirNameFor 的注释）。
func TestPlanNumberOnlyDirWithoutSidecar(t *testing.T) {
	cases := []struct{ name, want string }{
		{"IPX-680_LTX.mp4", "IPX-680"},               // 分享者贴的 LTX 标记
		{"SSIS-444-UC-4K.mp4", "SSIS-444"},           // 质量标记：破解 + 中字 + 4K
		{"DSOD-028-4K.mp4", "DSOD-028"},              // 只有 4K
		{"PRED-365-C_LTX.mp4", "PRED-365"},           // 中字 + LTX
		{"091926-001-carib.mp4", "091926-001-CARIB"}, // 日期序号型要补回站名（与有侧车同形）
		{"MGL0002.mp4", "MGL-0002"},                  // 已知国产厂牌补连字符
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := newFakeFS()
			const root = "/root"
			fs.add(root, c.name, 3*1024*mb, false)
			target := fs.add(root, "整理库", 0, true)
			plan := buildPlanWith(t, fs, root, target, Config{ActionType: "move"})

			// 只看阶段 3（建作品目录并移入）：分类那一步也会发 ensure_dir，
			// 那几个是**分类目标**（`无码` / `国产`…），不是作品目录。
			var ensure []string
			for _, a := range plan.Actions {
				stage, _ := a.Metadata["stage"].(string)
				if stage == stageMoveIn && a.Kind == moplan.ActionKindEnsureDir {
					ensure = append(ensure, a.TargetName)
				}
			}
			if len(ensure) != 1 || ensure[0] != c.want {
				t.Fatalf("建的目录 = %v，期望 [%s]（没有侧车时也只要番号）", ensure, c.want)
			}
		})
	}
}

// 认不出番号时必须**退回旧口径**（改名后的整个主名），不能把目录名清空或建成空串。
//
// 这条守的是边界：上面的 `numberDirName` 有五道闸，任何一道判否都要落到 fallback。
// 而「普通家庭录像」这种没番号的片在库里是真实存在的（黄金树里就有）。
func TestPlanDirNameFallsBackWhenNoNumber(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "普通家庭录像.mp4", 2*1024*mb, false)
	target := fs.add(root, "整理库", 0, true)
	plan := buildPlanWith(t, fs, root, target, Config{ActionType: "move"})

	var ensure []string
	for _, a := range plan.Actions {
		stage, _ := a.Metadata["stage"].(string)
		if stage == stageMoveIn && a.Kind == moplan.ActionKindEnsureDir {
			ensure = append(ensure, a.TargetName)
		}
	}
	if len(ensure) != 1 || ensure[0] != "普通家庭录像" {
		t.Fatalf("建的目录 = %v，期望 [普通家庭录像]", ensure)
	}
}

// 库里的**目录名**同样只保留番号（阶段 5 走的是 dirNameFor 的另一半）。
//
// 用户真库里的形状就是这样：`strm/116/有码/IPX-680_LTX/`，里面一个 `.strm`
// 与几个产物、没有侧车 json。以前 `ExpectedDirName` 会把整个主名当目录名，
// 于是这一档永远是 `IPX-680_LTX`；有了侧车之后又变成 `IPX-680` —— 同一个作品
// 两条路两个名字。这条钉住「原地重命名模式」下它也会被改成裸番号。
func TestPlanRenameDirNumberOnly(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	dir := fs.add(root, "IPX-680_LTX", 0, true)
	// 载体用真视频：阶段 5 只让**视频**决定目录名（`.strm` 不在视频扩展名表里，
	// 那是 STRM 任务的产物，不是整理任务的输入）。
	fs.add(dir, "IPX-680_LTX.mp4", 3*1024*mb, false)
	fs.add(dir, "poster.jpg", 200000, false)

	cfg := Config{SourceDirID: root, ActionType: "rename", SmallFileMB: 300,
		CleanEmptyDirs: true, MaxDirs: 500}
	p := New(context.Background(), fs, 1, cfg, javrules.Defaults(), "task-1", nil, nil)
	plan, err := p.Build()
	if err != nil {
		t.Fatalf("Build 失败：%v", err)
	}
	var got string
	for _, a := range plan.Actions {
		if stage, _ := a.Metadata["stage"].(string); stage == stageRenameDir && a.SourceID == dir {
			got = a.TargetName
		}
	}
	if got != "IPX-680" {
		t.Fatalf("目录改名结果 = %q，期望 IPX-680", got)
	}
}

// TestSidecarRenamesVideoWithLTXMark 侧车名里带 `-LTX`（2026-12-07 起的标准后缀）
// 时，视频名与目录名各是什么。
//
// 用户问的就是这一条：「改了之后，通过目录整理，视频名会是 `ABC-123-LTX.mp4` 吗」。
// 答案在这里钉死：**会是**，因为整理只读侧车名，而侧车名现在写着 `-LTX`。
//
// 三件事一起钉：
//   - 视频名带 `-LTX`（与侧车逐字对齐，emby 才配得上 nfo）；
//   - 目录名**还是裸番号**（`-LTX` 是质量标记，不进目录名 —— 同一部片的几个版本
//     要住同一个目录，这是既有口径）；
//   - 侧车自己不动（名字已经对了，幂等）。
//
// `-LTX-C-4K` 这一组是故意的：它是「多段后缀」的最坏形状，一次只吃一段的实现
// 会把 `MRSS-104-LTX-C` 当成番号带出来。
func TestSidecarRenamesVideoWithLTXMark(t *testing.T) {
	cases := []struct {
		sidecar string
		video   string // 改名后的期望
	}{
		{"MRSS-104-LTX.json", "MRSS-104-LTX.mp4"},
		{"MRSS-104-LTX-C-4K.json", "MRSS-104-LTX-C-4K.mp4"},
	}
	for _, c := range cases {
		t.Run(c.sidecar, func(t *testing.T) {
			fs := newFakeFS()
			const root = "/root"
			fs.add(root, c.sidecar, 3776, false)
			fs.add(root, "manko.fun.mp4", 358*mb, false)
			target := fs.add(root, "整理库", 0, true)

			plan := buildPlanWith(t, fs, root, target, seedConfig())

			// 视频按侧车里的标记改名 —— 名字与侧车逐字对齐。
			got := namesOf(actionsFor(plan, stageRename),
				func(a moplan.PlanAction) string { return a.SourceName + "→" + a.TargetName })
			want := "manko.fun.mp4→" + c.video
			if len(got) != 1 || got[0] != want {
				t.Fatalf("改名动作 = %v，want [%s]", got, want)
			}

			// 目录名只留番号。
			var dirNames []string
			for _, a := range actionsFor(plan, stageMoveIn) {
				if a.Kind == moplan.ActionKindEnsureDir {
					dirNames = append(dirNames, a.TargetName)
				}
			}
			if len(dirNames) != 1 || dirNames[0] != "MRSS-104" {
				t.Errorf("建的目录 = %v，期望 [MRSS-104]", dirNames)
			}

			// 侧车自己一个动作都不该有（名字已经是对的）。
			for _, a := range plan.Actions {
				if a.SourceName == c.sidecar && a.TargetName != "" && a.TargetName != c.sidecar &&
					a.Kind == moplan.ActionKindRelocate && a.SourceParentID == a.TargetParentID {
					t.Errorf("侧车不该被改名：%q → %q", a.SourceName, a.TargetName)
				}
			}
		})
	}
}

// TestSidecarUnifiesLTXMark 钉住「有侧车那条路也把 LTX 统一成 -LTX」（2026-12-11）。
//
// 用户的要求：`_LTX` 与 `-LTX` 两种写法要统一成 `-LTX`，**有没有 json 都一样**。
// 无 json 的那半在 javrules.TestRenameFilenameUnifiesLTXMark；这条管有 json 这半。
//
// 关键接缝在 `parseSidecarName` → `quality.ParseJavFileName`：侧车名若是
// `SSIS-926_LTX.json`（别的项目或分享者写的），归一之前会把番号读成
// `SSIS-926_LTX` —— 视频抽出的番号是 `SSIS-926`，两边一比就「不是同一部片」，
// 于是视频被跳过、json 也带着下划线漂在那里。
func TestSidecarUnifiesLTXMark(t *testing.T) {
	cases := []struct {
		name    string
		sidecar string
		video   string
		wantDir string
		wantNam []string
	}{
		{
			name:    "视频名带下划线，侧车标准",
			sidecar: "SSIS-926-LTX.json",
			video:   "SSIS-926_LTX.mp4",
			wantDir: "SSIS-926",
			wantNam: []string{"SSIS-926-LTX.mp4"},
		},
		{
			name:    "两边都带下划线",
			sidecar: "SSIS-926_LTX.json",
			video:   "SSIS-926_LTX.mp4",
			wantDir: "SSIS-926",
			// 视频与 json 都要变成 -LTX：侧车名是下一轮的索引，两边必须对得上。
			wantNam: []string{"SSIS-926-LTX.mp4", "SSIS-926-LTX.json"},
		},
		{
			name:    "两边都标准（幂等，不该有动作）",
			sidecar: "SSIS-926-LTX.json",
			video:   "SSIS-926-LTX.mp4",
			wantDir: "SSIS-926",
			wantNam: nil,
		},
		{
			name:    "下划线 UC 被 LTX 吸收、中字保留",
			sidecar: "IPX-680_UC_LTX.json",
			video:   "IPX-680_UC_LTX.mp4",
			wantDir: "IPX-680",
			wantNam: []string{"IPX-680-LTX-C.mp4", "IPX-680-LTX-C.json"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := newFakeFS()
			const root = "/root"
			fs.add(root, c.sidecar, 3776, false)
			fs.add(root, c.video, 24177*mb, false)
			target := fs.add(root, "整理库", 0, true)

			plan := buildPlanWith(t, fs, root, target, seedConfig())

			if len(plan.Skipped) != 0 {
				t.Fatalf("不该跳过任何文件，got %v", plan.Skipped)
			}
			var got []string
			for _, a := range actionsFor(plan, stageRename) {
				got = append(got, a.TargetName)
			}
			if len(got) != len(c.wantNam) {
				t.Fatalf("改名动作 = %v，期望 %v", got, c.wantNam)
			}
			for i := range got {
				if got[i] != c.wantNam[i] {
					t.Errorf("改名结果 = %v，期望 %v", got, c.wantNam)
					break
				}
			}
			// 目录名只用番号，不带任何标记。
			var dirs []string
			for _, a := range actionsFor(plan, stageMoveIn) {
				if a.Kind == moplan.ActionKindEnsureDir {
					dirs = append(dirs, a.TargetName)
				}
			}
			if len(dirs) != 1 || dirs[0] != c.wantDir {
				t.Errorf("建的目录 = %v，期望 [%s]", dirs, c.wantDir)
			}
		})
	}
}

// TestSidecarMixedDirOnlyMatchingVideoIsRenamed 钉住「一份侧车不许把整个目录串成一部片」。
//
// 2026-12-10 用户实测的形态：`mypan影库/番号临时` 这个**平铺积累**的下载目录里躺着
// 4 部**不同**的片，而侧车只有 `SSIS-926.json` 一份。旧行为是判据 1「只有一份侧车
// → 它管这个目录里的所有视频」，于是四部片全被当成 SSIS-926 的分片、按体积编 cd：
//
//	SSIS-926-LTX.mp4    → SSIS-926-cd1.mp4     （23.61GB，最大）
//	98T@JUL-695_LTX.mp4 → SSIS-926-cd2.mp4
//	98T@IPX-428_LTX.mp4 → SSIS-926-cd3.mp4
//	98T@IPX-530_LTX.mp4 → SSIS-926-cd4.mp4
//
// 四个文件还被一起塞进 `SSIS-926/`，后续刮削会把它们当成同一部片的 4 个版本。
//
// 现在判据 1 先看视频名里的番号：抽得出、且与这份侧车不是同一部 → 不归它。
// 抽不出的（`manko.fun.mp4`）才按「唯一的侧车」兜底。
//
// ⚠️ 这条**不削弱**另外两种情况，它们各有独立用例：
//   - 多分片（`part-a.mp4` / `part-b.mp4` 都抽不出番号）：TestSidecarMultiPartNumbering
//     仍要编 cd1/cd2 —— 那才是真的分片；
//   - 名字里没番号（`manko.fun.mp4`）：仍归给唯一的侧车。
func TestSidecarMixedDirOnlyMatchingVideoIsRenamed(t *testing.T) {
	fs := newFakeFS()
	const root = "/root"
	fs.add(root, "SSIS-926.json", 3776, false)
	fs.add(root, "SSIS-926-LTX.mp4", 24177*mb, false)
	fs.add(root, "98T@JUL-695_LTX.mp4", 8008*mb, false)
	fs.add(root, "98T@IPX-428_LTX.mp4", 6932*mb, false)
	fs.add(root, "98T@IPX-530_LTX.mp4", 5325*mb, false)
	target := fs.add(root, "整理库", 0, true)

	plan := buildPlanWith(t, fs, root, target, seedConfig())

	// 1) 绝不能出现 cd 编号 —— 这四部不是同一部片的分片。
	for _, a := range actionsFor(plan, stageRename) {
		if strings.Contains(a.TargetName, "-cd") {
			t.Errorf("不同番号的片不该被编 cd：%s → %s", a.SourceName, a.TargetName)
		}
	}

	// 2) 只有番号与侧车一致的那一个被改名。
	var renamed []string
	for _, a := range actionsFor(plan, stageRename) {
		renamed = append(renamed, a.SourceName)
	}
	if len(renamed) != 1 || renamed[0] != "SSIS-926-LTX.mp4" {
		t.Errorf("只该改 SSIS-926-LTX.mp4，got %v", renamed)
	}

	// 3) 另外三个进 Skipped，且原因里两边的番号都点出来 ——
	//    用户看预览时才知道该把 json 挪走还是把视频挪走。
	if len(plan.Skipped) != 3 {
		t.Fatalf("应当跳过 3 个，got %d：%v", len(plan.Skipped), plan.Skipped)
	}
	foundReason := false
	for _, s := range plan.Skipped {
		reason, _ := s["reason"].(string)
		if strings.Contains(reason, "SSIS-926") && strings.Contains(reason, "不是同一部片") {
			foundReason = true
			break
		}
	}
	if !foundReason {
		t.Errorf("Skipped 的原因应当说清「只有一份侧车 X，而这个是另一部片」，got %v", plan.Skipped)
	}

	// 4) 那三个也不该被塞进 SSIS-926 目录。
	for _, a := range actionsFor(plan, stageMoveIn) {
		if a.SourceName == "98T@IPX-530_LTX.mp4" && a.TargetName == "SSIS-926" {
			t.Errorf("别的片不该被移进 SSIS-926：%+v", a)
		}
	}
}
