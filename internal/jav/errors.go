package jav

import (
	"errors"

	"litepan/internal/domain"
	"litepan/internal/jav/javdb"
)

// 不翻译的后果实测过：一条请求在上游 404（比如影片 id 不存在）时，错误原样
// 冒到 API 层，`writeErr` 认不出它是领域错误，于是统一按内部错误处理 ——
// 用户看到的是「服务内部错误」500。
//
// 那句话的问题不是不准确，是**不可行动**：它把「上游说这个 id 不存在」
// 和「数据库炸了」显示成同一句话，用户既不知道是自己填错了还是系统坏了，
// 也不知道该等一等还是去改配置。
//
// 已经是领域错误的原样返回，避免把「没有可用的推送目标」这类本来就准确的
// 文案包成「驱动错误：没有可用的推送目标」。
// WrapUpstreamErr 是 upstreamErr 的导出形态，给 API 层翻译底层错误用。
//
// 为什么需要：handler 里直接把 err 交给 writeErr 时，认不出领域错误的会被统一
// 按「服务内部错误 500」返回。用户看到那句话既不知道是哪儿坏了，也不知道该改
// 什么 —— 而真实原因往往很具体（trawl 连不上、域名不存在）。见 api/jav.go 的
// ltxCatalogStep。
func WrapUpstreamErr(err error) error { return upstreamErr(err) }

func upstreamErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *domain.AppError
	if errors.As(err, &ae) {
		return err
	}
	// 身份类错误单独翻：上游只说「請登錄帳號」，用户既不知道是 token 废了
	// 还是账号被封，也不知道该去哪改。把**下一步动作**写进文案里，
	// 这是「功能坏了但没人知道为什么」那一类反馈的正面修法。
	if msg, ok := authErrHint(err); ok {
		return domain.Errorf(domain.CodePermissionDenied, "%s", msg)
	}
	return domain.Errorf(domain.CodeDriverError, "%s", err.Error())
}

// authErrHint 把上游的身份错误翻成「看得懂 + 能动手」的一句话。
func authErrHint(err error) (string, bool) {
	switch javdb.AuthAction(err) {
	case javdb.ActionBannedUser:
		return "JAVDB 账号已被封禁（上游原话：" + err.Error() +
			"）。重新登录没有用，请到「番号相关设置 → 数据源」换一个账号，" +
			"或者直接粘贴一串别的账号的 token。", true
	case javdb.ActionJWTVerificationError, javdb.ActionAuthRequired:
		return "JAVDB 登录已失效（上游原话：" + err.Error() +
			"）。请到「番号相关设置 → 数据源」重新登录，或直接粘贴 token。", true
	}
	return "", false
}
