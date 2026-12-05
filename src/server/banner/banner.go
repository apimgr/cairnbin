package banner

import (
	"io"

	common "github.com/apimgr/cairnbin/src/common/banner"
)

type ServerBannerInfo = common.ServerBannerInfo
type layout struct {
	width int
	plain bool
}

func WriteServerStartupBanner(w io.Writer, info ServerBannerInfo) {
	common.WriteServerStartupBanner(w, info)
}

func PrintServerStartupBanner(info ServerBannerInfo) {
	common.PrintServerStartupBanner(info)
}

func renderServerStartupBanner(info ServerBannerInfo, target layout) string {
	return common.RenderServerStartupBannerAtWidth(info, target.width, target.plain)
}
