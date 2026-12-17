package tgsrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 频道里还有一种帖子：正文没字、也没有网盘按钮，直接挂着 ebook 附件。
// 以前这类帖被当成空帖整条丢掉 —— 文件名就是书名，丢了等于搜不到这本书。
const fixtureAttachment = `<html><body>
<div class="tgme_widget_message_wrap js-widget_message_wrap">
  <div class="tgme_widget_message" data-post="bookworm/2048">
    <div class="tgme_widget_message_bubble">
      <div class="tgme_widget_message_document">
        <div class="tgme_widget_message_document_title">诡秘之主 全集 精校.epub</div>
        <div class="tgme_widget_message_document_extra">12.3 MB</div>
      </div>
      <a class="tgme_widget_message_date" href="https://t.me/bookworm/2048"><time datetime="2026-12-08T02:00:00+00:00">Dec 8</time></a>
    </div>
  </div>
</div>
<div class="tgme_widget_message_wrap js-widget_message_wrap">
  <div class="tgme_widget_message" data-post="bookworm/2047">
    <div class="tgme_widget_message_bubble">
      <div class="tgme_widget_message_document">
        <div class="tgme_widget_message_document_title">《雪中悍刀行》图文版.pdf</div>
        <div class="tgme_widget_message_document_extra">8.1 MB</div>
      </div>
      <div class="tgme_widget_message_text" dir="auto">合集：<br/>🔽 <a href="https://pan.quark.cn/s/abc2047">夸克</a></div>
    </div>
  </div>
</div>
</body></html>`

func TestParseAttachmentOnlyPost(t *testing.T) {
	p, err := ParsePage("bookworm", strings.NewReader(fixtureAttachment))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Posts) != 2 {
		t.Fatalf("两条帖子都该留下，实际 %d", len(p.Posts))
	}
	first := p.Posts[0]
	if len(first.Files) != 1 || first.Files[0].Name != "诡秘之主 全集 精校.epub" {
		t.Fatalf("附件名没解出来：%+v", first.Files)
	}
	if first.Files[0].Size != "12.3 MB" {
		t.Fatalf("附件大小没解出来：%q", first.Files[0].Size)
	}
}

func TestCollectAttachmentOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(fixtureAttachment))
	}))
	defer srv.Close()

	c, _ := Client("", 5e9)
	res, err := Collect(context.Background(), c, "bookworm", Options{Base: srv.URL, Pages: 1})
	if err != nil {
		t.Fatal(err)
	}
	// 第一帖：只有附件 → 记一条 tgfile；第二帖：附件 + 夸克按钮 → 只记网盘链接
	if len(res.Links) != 2 {
		t.Fatalf("应抽出 2 条，实际 %d：%+v", len(res.Links), res.Links)
	}
	var attach, quark *Link
	for i := range res.Links {
		switch res.Links[i].DriveType {
		case "tgfile":
			attach = &res.Links[i]
		case "quark":
			quark = &res.Links[i]
		}
	}
	if attach == nil {
		t.Fatal("附件帖没被记成资源")
	}
	if attach.Title != "诡秘之主 全集 精校" {
		t.Fatalf("书名没从附件名里洗干净：%q", attach.Title)
	}
	if !strings.Contains(attach.URL, "/bookworm/2048") {
		t.Fatalf("附件资源应指回原帖：%q", attach.URL)
	}
	if quark == nil {
		t.Fatal("带网盘按钮的帖子漏了")
	}
	// 有按钮的帖优先用附件名当书名，比正文的「合集」准
	if !strings.Contains(quark.Title, "雪中悍刀行") || !strings.Contains(quark.Title, "图文版") {
		t.Fatalf("按钮链接的标题该取附件名，实际 %q", quark.Title)
	}
}
