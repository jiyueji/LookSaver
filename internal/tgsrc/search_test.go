package tgsrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 搜索结果页的真实形态：链接挂在 <a href> 上，或被包成「pan.quark.cn/s/xxx」的半截文字。
const searchPage1 = `<html><body>
<div class="tgme_channel_info_header_title"><span>书之领域图书馆</span></div>
<div class="tgme_widget_message" data-post="BooksRealm/8740">
  <div class="tgme_widget_message_text" dir="auto">标题：亚特兰蒂斯2：末日病毒 [小说文学]<br/>链接： <a href="https://pan.quark.cn/s/cc5e1443a009" target="_blank">pan.quark.cn/s/cc5e1443a009</a></div>
</div>
<div class="tgme_widget_message" data-post="BooksRealm/8705">
  <div class="tgme_widget_message_text" dir="auto">标题：亚特兰蒂斯3：边界 [小说文学]<br/>链接： <a href="https://pan.baidu.com/s/1R_GpHw8F4jZqoO-iKcuRHA?pwd=8888" target="_blank">百度网盘</a></div>
</div>
</body></html>`

const searchPage2 = `<html><body>
<div class="tgme_widget_message" data-post="BooksRealm/1934">
  <div class="tgme_widget_message_text" dir="auto">《亚特兰蒂斯》三部曲<br/>🔽 <a href="https://www.alipan.com/s/zk7UHmAVeJn">阿里</a></div>
</div>
</body></html>`

func TestSearchUsesQueryAndFollowsBefore(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if got := r.URL.Query().Get("q"); got != "亚特兰蒂斯" {
			t.Errorf("搜索词没带过去：%q", got)
		}
		switch r.URL.Query().Get("before") {
		case "":
			_, _ = w.Write([]byte(searchPage1))
		case "8705":
			_, _ = w.Write([]byte(searchPage2))
		default:
			// 再往前就没有命中了：真实 t.me 这里是一页没有消息的频道信息页
			_, _ = w.Write([]byte(`<html><body><div class="tgme_channel_info_header_title">书之领域图书馆</div></body></html>`))
		}
	}))
	defer srv.Close()

	c, err := Client("", 5e9)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Search(context.Background(), c, srv.URL, "@BooksRealm", "亚特兰蒂斯", 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != 2 {
		t.Fatalf("应翻 2 页（第 3 页没命中了就停），实际 %d", res.Pages)
	}
	if res.Posts != 3 {
		t.Fatalf("3 条命中帖，实际 %d", res.Posts)
	}
	if len(res.Links) != 3 {
		t.Fatalf("3 条链接，实际 %d：%+v", len(res.Links), res.Links)
	}
	if res.MaxID != 8740 {
		t.Fatalf("MaxID 不对：%d", res.MaxID)
	}
	// 第二页必须带上一页里最小的 id 往前翻
	if len(queries) < 2 || !strings.Contains(queries[1], "before=8705") {
		t.Fatalf("第二页没带 before：%v", queries)
	}

	byDrive := map[string]string{}
	for _, l := range res.Links {
		byDrive[l.DriveType] = l.Passcode
	}
	if byDrive["baidu"] != "8888" {
		t.Fatalf("百度链接的 ?pwd= 没抠出来：%q", byDrive["baidu"])
	}
	// 「标题：xxx [分类]」要洗成书名，否则和书源并不到一张卡上
	for _, l := range res.Links {
		if strings.Contains(l.Title, "标题") || strings.Contains(l.Title, "[") {
			t.Fatalf("标题没洗干净：%q", l.Title)
		}
	}
}

func TestSearchEmptyResultIsNotError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 频道存在但没有命中：页面只有频道信息，没有消息
		_, _ = w.Write([]byte(`<html><body><div class="tgme_channel_info_header_title">某频道</div></body></html>`))
	}))
	defer srv.Close()

	c, err := Client("", 5e9)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Search(context.Background(), c, srv.URL, "books", "不存在的书", 1)
	if err != nil {
		t.Fatalf("0 条命中不该报错：%v", err)
	}
	if len(res.Links) != 0 || res.Posts != 0 {
		t.Fatalf("应无结果，实际 %+v", res)
	}
}
