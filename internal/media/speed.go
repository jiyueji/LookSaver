package media

// 线路测速：详情页点「测速」之后，每条线路各探一次首集地址，
// 给出「多少毫秒能拿到第一个字节」。
//
// 为什么不是 ping：采集站的站根常年是通的，卡的是 m3u8 / 分片那台机器，
// 而且很多站按 Referer 挡盗链。所以这里必须带着源配置里的 Referer 真去要一小段。
//
// 只测首集（或当前这一集），不把整季都探一遍——用户要的是「哪条线路快」，不是体检报告。

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// EditionSpeed 是一条线路的测速结果。
type EditionSpeed struct {
	Edition   int    `json:"edition"`
	Provider  string `json:"provider"`
	Quality   string `json:"quality"`
	Carrier   string `json:"carrier"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latencyMs"`
	Error     string `json:"error,omitempty"`
}

// speedTimeout 单条线路最多等这么久：超过 6 秒的线路本来也不适合当默认。
const speedTimeout = 6 * time.Second

// SpeedTest 并发测所有线路。ep 传 0 表示用每条线路自己的第一集。
func (e *Engine) SpeedTest(ctx context.Context, itemID string, ep int) ([]EditionSpeed, error) {
	it, err := e.Get(itemID)
	if err != nil {
		return nil, err
	}
	out := make([]EditionSpeed, len(it.Editions))
	var wg sync.WaitGroup

	for i, ed := range it.Editions {
		out[i] = EditionSpeed{Edition: i, Provider: ed.Provider, Quality: ed.Quality, Carrier: ed.Carrier}
		one, ok := pickEpisode(ed, ep)
		if !ok {
			out[i].Error = "这条线路没有可播的集"
			continue
		}
		if strings.HasPrefix(one.URL, "music:") {
			out[i].Error = "音乐条目请直接在播放器里听"
			continue
		}
		wg.Add(1)
		go func(i int, ed Edition, upstream string) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, speedTimeout)
			defer cancel()
			start := time.Now()
			err := e.touchUpstream(cctx, ed.Provider, upstream)
			out[i].LatencyMS = time.Since(start).Milliseconds()
			if err != nil {
				out[i].Error = humanErr(err)
				return
			}
			out[i].OK = true
		}(i, ed, one.URL)
	}
	wg.Wait()
	return out, nil
}

func pickEpisode(ed Edition, ep int) (Episode, bool) {
	if len(ed.Episodes) == 0 {
		return Episode{}, false
	}
	for _, one := range ed.Episodes {
		if one.Idx == ep {
			return one, true
		}
	}
	return ed.Episodes[0], true
}

// touchUpstream 要 4KB 就够：够判断通不通、也够量出首字节延迟。
func (e *Engine) touchUpstream(ctx context.Context, providerName, upstream string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", "bytes=0-4095")
	e.applySourceHeaders(req, providerName)
	resp, err := e.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("源站返回 %d", resp.StatusCode)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// FastestEdition 给前端一个「建议默认」的下标：最快的在线线路，都没测通就 -1。
func FastestEdition(list []EditionSpeed) int {
	sorted := make([]EditionSpeed, 0, len(list))
	for _, s := range list {
		if s.OK && s.Carrier == CarrierLive {
			sorted = append(sorted, s)
		}
	}
	if len(sorted) == 0 {
		return -1
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].LatencyMS < sorted[j].LatencyMS })
	return sorted[0].Edition
}
