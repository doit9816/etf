//go:build !windows

// shot_text.go - 在图片上绘制文字（macOS 用系统中文字体，其它平台退回内置位图字体）
package main

import (
	"errors"
	"image"
	"image/color"
	"os"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	faceOnce sync.Once
	ttfData  []byte
	ttfErr   error
)

// 系统里能找到一款中文字体就行
var cjkFontPaths = []string{
	"/System/Library/Fonts/PingFang.ttc",
	"/System/Library/Fonts/STHeiti Medium.ttc",
	"/System/Library/Fonts/Hiragino Sans GB.ttc",
	"/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
	"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
}

func loadCJKFont() ([]byte, error) {
	faceOnce.Do(func() {
		for _, p := range cjkFontPaths {
			if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
				ttfData = b
				return
			}
		}
		ttfErr = errors.New("未找到中文字体，文字标注仅支持英文")
	})
	return ttfData, ttfErr
}

func makeFace(size float32) font.Face {
	if data, err := loadCJKFont(); err == nil {
		coll, err := opentype.ParseCollection(data)
		if err == nil && coll.NumFonts() > 0 {
			f, err := coll.Font(0)
			if err == nil {
				if fce, err := opentype.NewFace(f, &opentype.FaceOptions{
					Size: float64(size), DPI: 72, Hinting: font.HintingFull,
				}); err == nil {
					return fce
				}
			}
		}
	}
	return basicfont.Face7x13
}

func drawText(img *image.RGBA, x, y int, s string, c color.NRGBA, size float32) error {
	if size < 8 {
		size = 8
	}
	face := makeFace(size)
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(color.RGBA{R: c.R, G: c.G, B: c.B, A: 255}),
		Face: face,
		Dot:  fixed.P(x, y+int(size)),
	}
	d.DrawString(s)
	return nil
}
