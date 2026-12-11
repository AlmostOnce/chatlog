// Package thumb 生成聊天图片的缩略图。
//
// 只依赖标准库：手机上多引一个图像处理依赖就多几百 KB 体积和一层 CGO 风险，
// 而这里需要的只是「按面积平均缩小 + 编码 JPEG」，用 image 包足够。
package thumb

import (
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // 注册 PNG 解码器，导出里的表情/截图常见 PNG
	"io"
)

// DefaultMaxEdge 是缩略图长边像素数。320 在 3x 屏上约等于 100dp，
// 聊天列表里的方图足够清晰，单张 JPEG 通常 10–25 KB。
const DefaultMaxEdge = 320

// Generate 从 r 读原图，缩放后以 JPEG 写入 w，返回输出宽高。
// 解码失败（不是图片、或是视频）时返回错误，由调用方回退到原图。
func Generate(r io.Reader, w io.Writer, maxEdge int) (int, int, error) {
	src, _, err := image.Decode(r)
	if err != nil {
		return 0, 0, err
	}
	dst := Scale(src, maxEdge)
	if err := jpeg.Encode(w, dst, &jpeg.Options{Quality: 82}); err != nil {
		return 0, 0, err
	}
	b := dst.Bounds()
	return b.Dx(), b.Dy(), nil
}

// Scale 用面积平均（box filter）缩放。缩小时它对每个目标像素取源图对应
// 矩形内所有像素的均值，效果接近双线性但不会像最近邻那样产生锯齿。
func Scale(src image.Image, maxEdge int) *image.RGBA {
	if maxEdge <= 0 {
		maxEdge = DefaultMaxEdge
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}

	nw, nh := sw, sh
	if sw > maxEdge || sh > maxEdge {
		if sw >= sh {
			nw = maxEdge
			nh = int(float64(sh)*float64(maxEdge)/float64(sw) + 0.5)
			if nh < 1 {
				nh = 1
			}
		} else {
			nh = maxEdge
			nw = int(float64(sw)*float64(maxEdge)/float64(sh) + 0.5)
			if nw < 1 {
				nw = 1
			}
		}
	}

	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0 := b.Min.Y + y*sh/nh
		y1 := b.Min.Y + (y+1)*sh/nh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < nw; x++ {
			x0 := b.Min.X + x*sw/nw
			x1 := b.Min.X + (x+1)*sw/nw
			if x1 <= x0 {
				x1 = x0 + 1
			}

			var rs, gs, bs, as uint64
			var n uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					// RGBA() 返回的是预乘 alpha 的 16 位分量，直接求均值即可
					r16, g16, b16, a16 := src.At(xx, yy).RGBA()
					rs += uint64(r16)
					gs += uint64(g16)
					bs += uint64(b16)
					as += uint64(a16)
					n++
				}
			}
			if n == 0 {
				n = 1
			}

			// 预乘分量叠加到白底：result = premult + (1 - alpha) * white。
			// JPEG 不支持透明，PNG 的透明区若直接丢弃会变成黑块。
			a := float64(as/n) / 65535
			r8 := clamp8(float64(rs/n)/65535 + (1 - a))
			g8 := clamp8(float64(gs/n)/65535 + (1 - a))
			b8 := clamp8(float64(bs/n)/65535 + (1 - a))
			dst.SetRGBA(x, y, color.RGBA{R: r8, G: g8, B: b8, A: 255})
		}
	}
	return dst
}

func clamp8(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 255
	}
	return uint8(v*255 + 0.5)
}
