package media

import (
	"bytes"
	"image"
	"image/color"
	_ "image/gif" // decodificadores registrados para image.Decode
	"image/jpeg"
	_ "image/png"
)

const (
	thumbnailSide = 72
	// Imagem maior que isso não é decodificada para miniatura (teto de memória por requisição).
	maxThumbnailPixels = 40_000_000
)

type imageMeta struct {
	width, height uint32
	thumbnail     []byte
}

// describeImage lê as dimensões e gera a miniatura JPEG que o WhatsApp mostra antes do download.
// ok=false para formato que a biblioteca padrão não lê (ex.: webp): a imagem segue sem miniatura.
func describeImage(data []byte) (imageMeta, bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return imageMeta{}, false
	}
	meta := imageMeta{width: uint32(cfg.Width), height: uint32(cfg.Height)}
	if int64(cfg.Width)*int64(cfg.Height) > maxThumbnailPixels {
		return meta, true
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return meta, true
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, shrink(src, thumbnailSide), &jpeg.Options{Quality: 50}); err == nil {
		meta.thumbnail = out.Bytes()
	}
	return meta, true
}

// shrink reduz a imagem para caber em side x side, por amostragem do vizinho mais próximo.
func shrink(src image.Image, side int) image.Image {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	tw, th := side, side
	if w >= h {
		th = max(1, h*side/w)
	} else {
		tw = max(1, w*side/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy := bounds.Min.Y + y*h/th
		for x := 0; x < tw; x++ {
			sx := bounds.Min.X + x*w/tw
			r, g, b, a := src.At(sx, sy).RGBA()
			// Fundo branco para transparência: JPEG não tem canal alfa.
			if a < 0xffff {
				inv := 0xffff - a
				r, g, b = r+inv, g+inv, b+inv
			}
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: 0xff})
		}
	}
	return dst
}
