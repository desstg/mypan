package jav

import "testing"

// TestImageAllowedHost 钉住图片代理的域名白名单。
//
// 这份白名单是「上游换 CDN」时最先被打脸的地方：白名单是手工列的，上游一换域，
// 接口就回 403「不允许代理该域名」，而界面上看到的是**卡片一片空白** ——
// 没有任何一条日志会指向白名单（2026-12-06 就是这么坏掉的：上游把封面挪到了
// tp.mllsh.com，本地库里 2/3 的封面都在那个域名上）。
func TestImageAllowedHost(t *testing.T) {
	allow := []string{
		"tp.spfcas.com",
		"tp.mllsh.com",     // 2026-12 上游新 CDN
		"c0.jdbstatic.com", // 官网页面的封面/头像
		"c1.jdbstatic.com", // CDN 会按负载分到 c0/c1/c2
		"pics.javbus.com",
		"pics.dmm.co.jp",
		"upload.wikimedia.org",
	}
	for _, h := range allow {
		if !imageAllowedHost(h) {
			t.Errorf("%s 应当允许代理", h)
		}
	}

	deny := []string{
		"",
		"127.0.0.1",          // 内网回环
		"169.254.169.254",    // 云元数据端点
		"evil-jdbstatic.com", // 后缀相似但不属于自家域
		"evilmllsh.com",
		"mllsh.com.evil.com",
		"jdbstatic.com.evil.com",
	}
	for _, h := range deny {
		if imageAllowedHost(h) {
			t.Errorf("%s 不该被放行（这是 SSRF 的入口）", h)
		}
	}
}
