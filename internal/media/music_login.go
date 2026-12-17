package media

// 网易云扫码登录：只做两件事——要一个二维码 key、问这个 key 有没有被扫。
//
// 登录态（Cookie）拿回来以后写进音乐源配置，播放时要直链时一起带上。
// 注意：二维码接口是网易网页版自己在用的老接口，不是开放 API，随时可能变。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

const neteaseQRHost = "https://music.163.com"

// QRLogin 是一次待扫的二维码。
type QRLogin struct {
	Key    string `json:"key"`
	URL    string `json:"url"`
	Image  string `json:"image"` // data:image/png;base64,...，前端直接当 img src
	Expire int    `json:"expire"`
}

// QRState 是轮询结果。state 只有四种：waiting / scanned / confirmed / expired。
type QRState struct {
	State  string `json:"state"`
	Msg    string `json:"msg"`
	Cookie string `json:"cookie,omitempty"`
}

func (e *Engine) neteaseGet(ctx context.Context, u string) ([]byte, *http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	req.Header.Set("Referer", "https://music.163.com/")
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("连不上网易：%w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp, err
	}
	return body, resp, nil
}

// NeteaseQRNew 要一个新的二维码。
func (e *Engine) NeteaseQRNew(ctx context.Context) (*QRLogin, error) {
	return e.neteaseQRNewAt(ctx, neteaseQRHost)
}

// neteaseQRNewAt 把域名拆出来，单测才好指向本地假服务
func (e *Engine) neteaseQRNewAt(ctx context.Context, host string) (*QRLogin, error) {
	body, _, err := e.neteaseGet(ctx, host+"/api/login/qrcode/unikey?type=1")
	if err != nil {
		return nil, err
	}
	var r struct {
		Code   int    `json:"code"`
		Unikey string `json:"unikey"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("网易返回的不是 JSON：%s", headOf(body))
	}
	if r.Unikey == "" {
		return nil, fmt.Errorf("网易没给二维码 key（code=%d）", r.Code)
	}

	loginURL := host + "/login?codekey=" + url.QueryEscape(r.Unikey)
	png, err := qrcode.Encode(loginURL, qrcode.Medium, 360)
	if err != nil {
		return nil, err
	}
	return &QRLogin{
		Key:    r.Unikey,
		URL:    loginURL,
		Image:  "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		Expire: 180,
	}, nil
}

// NeteaseQRCheck 问一次状态。803 会把 Cookie 一起给回来。
func (e *Engine) NeteaseQRCheck(ctx context.Context, key string) (*QRState, error) {
	return e.neteaseQRCheckAt(ctx, neteaseQRHost, key)
}

func (e *Engine) neteaseQRCheckAt(ctx context.Context, host, key string) (*QRState, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, fmt.Errorf("缺少二维码 key")
	}
	u := host + "/api/login/qrcode/client/login?type=1&key=" + url.QueryEscape(key)
	body, resp, err := e.neteaseGet(ctx, u)
	if err != nil {
		return nil, err
	}
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Cookie  string `json:"cookie"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("网易返回的不是 JSON：%s", headOf(body))
	}
	st := &QRState{Msg: r.Message}
	switch r.Code {
	case 800:
		st.State = "expired"
		st.Msg = "二维码过期了，重新要一张"
	case 801:
		st.State = "waiting"
		st.Msg = "等待扫码"
	case 802:
		st.State = "scanned"
		st.Msg = "已扫码，等你在手机上点确认"
	case 803:
		st.State = "confirmed"
		st.Msg = "登录成功"
		st.Cookie = strings.TrimSpace(r.Cookie)
		if st.Cookie == "" && resp != nil {
			// 有的版本只回 Set-Cookie，不放在 JSON 里
			var parts []string
			for _, c := range resp.Cookies() {
				if c.Name == "MUSIC_U" || c.Name == "__csrf" || c.Name == "MUSIC_A" || c.Name == "NMTID" {
					parts = append(parts, c.Name+"="+c.Value)
				}
			}
			st.Cookie = strings.Join(parts, "; ")
		}
		if st.Cookie == "" {
			st.State = "failed"
			st.Msg = "登录成功但没拿到 Cookie，换「填 Cookie」手动贴一次"
		}
	default:
		st.State = "failed"
		if st.Msg == "" {
			st.Msg = fmt.Sprintf("网易返回 code=%d", r.Code)
		}
	}
	return st, nil
}

func headOf(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 180 {
		s = s[:180] + "…"
	}
	if s == "" {
		return "(空响应)"
	}
	return s
}
