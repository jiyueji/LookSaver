// 假的 t.me：本地联调用，让「抓频道」这条路在没网的机器上也能跑通。
//
// 用法：
//   go run ./scripts/faketg :18240
//   LOOKSAVER_TG_BASE=http://127.0.0.1:18240 looksaver serve
//
// 它只实现两件事：/s/<channel> 返回一份结构跟真实预览页一致的 HTML，
// 带 ?before= 时返回 404（表示「翻到底了」）。

package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
)

const page = `<html><body>
<div class="tgme_channel_info_header_title"><span dir="auto">书虫频道</span></div>

<div class="tgme_widget_message_wrap"><div class="tgme_widget_message" data-post="%[1]s/1024">
<div class="tgme_widget_message_bubble"><div class="tgme_widget_message_text" dir="auto">【今日更新】<br/>《剑来》txt 精校版<br/>链接：https://pan.quark.cn/s/jianlai2026<br/>提取码：6a1b</div>
<a class="tgme_widget_message_date" href="https://t.me/%[1]s/1024"><time datetime="2026-12-05T09:00:00+00:00">Dec 5</time></a>
</div></div></div>

<div class="tgme_widget_message_wrap"><div class="tgme_widget_message" data-post="%[1]s/1023">
<div class="tgme_widget_message_bubble"><div class="tgme_widget_message_text" dir="auto">两本一起，自取<br/>https://pan.quark.cn/s/dafeng888?entry=share&amp;pwd=2c3d<br/>https://www.alipan.com/s/buchang9</div>
</div></div></div>

<div class="tgme_widget_message_wrap"><div class="tgme_widget_message" data-post="%[1]s/1022">
<div class="tgme_widget_message_bubble"><div class="tgme_widget_message_text" dir="auto">这本也补一下：《诡秘之主》番外<br/>https://pan.quark.cn/s/guimi2026<br/>提取码：9x7b</div>
</div></div></div>

<div class="tgme_widget_message_wrap"><div class="tgme_widget_message" data-post="%[1]s/1021">
<div class="tgme_widget_message_bubble"><a class="tgme_widget_message_photo_wrap" href="https://t.me/%[1]s/1021"></a></div>
</div></div>
</body></html>`

func main() {
	addr := ":18240"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}
	http.HandleFunc("/s/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("before") != "" {
			http.NotFound(w, r) // 到底了
			return
		}
		channel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/s/"), "/")
		if channel == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, page, channel)
	})
	log.Printf("fake t.me 听在 %s（试: curl %s/s/bookworm）", addr, "http://127.0.0.1"+addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
