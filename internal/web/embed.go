package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// FS 返回内嵌的前端构建产物；开发时可用 LOOKSAVER_WEB_DIR 指向 web/dist。
func FS() (fs.FS, error) {
	return fs.Sub(dist, "dist")
}
