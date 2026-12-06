package bridge

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"strings"

	"github.com/disintegration/imaging"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	_ "golang.org/x/image/webp"
)

func imageMime(b []byte) string {
	if len(b) >= 3 && bytes.Equal(b[:3], []byte{255, 216, 255}) && (len(b) == 3 || b[3] != 247) {
		return "image/jpeg"
	}
	if len(b) >= 16 && bytes.Equal(b[:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) && binary.BigEndian.Uint32(b[8:12]) == 13 && string(b[12:16]) == "IHDR" {
		for i := 8; i+8 <= len(b); {
			kind := string(b[i+4 : i+8])
			if kind == "acTL" {
				return ""
			}
			if kind == "IDAT" {
				break
			}
			n := int(binary.BigEndian.Uint32(b[i : i+4]))
			if n > len(b)-i-12 {
				break
			}
			i += n + 12
		}
		return "image/png"
	}
	if bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a")) {
		return "image/gif"
	}
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return "image/webp"
	}
	if len(b) >= 26 && string(b[:2]) == "BM" {
		size := binary.LittleEndian.Uint32(b[2:6])
		offset := binary.LittleEndian.Uint32(b[10:14])
		dib := binary.LittleEndian.Uint32(b[14:18])
		if size != 0 && size < 26 || offset < 14+dib || size != 0 && offset >= size {
			return ""
		}
		plane, bpp := uint16(0), uint16(0)
		if dib == 12 {
			plane = binary.LittleEndian.Uint16(b[22:24])
			bpp = binary.LittleEndian.Uint16(b[24:26])
		} else if dib >= 40 && dib <= 124 && len(b) >= 30 {
			plane = binary.LittleEndian.Uint16(b[26:28])
			bpp = binary.LittleEndian.Uint16(b[28:30])
		}
		if plane == 1 && (bpp == 1 || bpp == 4 || bpp == 8 || bpp == 16 || bpp == 24 || bpp == 32) {
			return "image/bmp"
		}
	}
	return ""
}
func readImage(reader io.Reader, mime string) (*mcp.CallToolResult, error) {
	b, err := io.ReadAll(io.LimitReader(reader, 64*1024*1024+1))
	if err != nil {
		return nil, err
	}
	omitted := func() *mcp.CallToolResult {
		r := textResult("Read image file [" + mime + "]\n[Image omitted: could not be resized below the inline image size limit.]")
		r.StructuredContent = map[string]any{"result": resultText(r)}
		return r
	}
	if len(b) > 64*1024*1024 {
		return omitted(), nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 32*1024*1024 {
		return omitted(), nil
	}
	img, err := imaging.Decode(bytes.NewReader(b), imaging.AutoOrientation(true))
	if err != nil {
		return omitted(), nil
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := b
	outMime := mime
	notes := []string{}
	if mime == "image/bmp" {
		var buf bytes.Buffer
		if err = png.Encode(&buf, img); err != nil {
			return omitted(), nil
		}
		out = buf.Bytes()
		outMime = "image/png"
		notes = append(notes, "[Image converted from image/bmp to image/png.]")
	}
	const maxEncoded = 4718592
	if w > 2000 || h > 2000 || base64.StdEncoding.EncodedLen(len(out)) >= maxEncoded {
		nw, nh := w, h
		if nw > 2000 {
			nh = int(math.Round(float64(nh) * 2000 / float64(nw)))
			nw = 2000
		}
		if nh > 2000 {
			nw = int(math.Round(float64(nw) * 2000 / float64(nh)))
			nh = 2000
		}
		nw = max(nw, 1)
		nh = max(nh, 1)
		found := false
		for {
			resized := imaging.Resize(img, nw, nh, imaging.Lanczos)
			var p, j bytes.Buffer
			_ = png.Encode(&p, resized)
			_ = jpeg.Encode(&j, resized, &jpeg.Options{Quality: 80})
			candidates := [][]byte{p.Bytes(), j.Bytes()}
			mimes := []string{"image/png", "image/jpeg"}
			if j.Len() < p.Len() {
				candidates[0], candidates[1] = candidates[1], candidates[0]
				mimes[0], mimes[1] = mimes[1], mimes[0]
			}
			for _, q := range []int{85, 70, 55, 40} {
				var buf bytes.Buffer
				_ = jpeg.Encode(&buf, resized, &jpeg.Options{Quality: q})
				candidates = append(candidates, buf.Bytes())
				mimes = append(mimes, "image/jpeg")
			}
			for i, candidate := range candidates {
				if len(candidate) > 0 && base64.StdEncoding.EncodedLen(len(candidate)) < maxEncoded {
					out = candidate
					outMime = mimes[i]
					found = true
					break
				}
			}
			if found {
				notes = append(notes, fmt.Sprintf("[Image: original %dx%d, displayed at %dx%d. Multiply coordinates by %.2f to map to original image.]", w, h, nw, nh, float64(w)/float64(nw)))
				break
			}
			if nw == 1 && nh == 1 {
				break
			}
			nw = max(1, int(float64(nw)*.75))
			nh = max(1, int(float64(nh)*.75))
		}
		if !found {
			return omitted(), nil
		}
	}
	note := "Read image file [" + outMime + "]"
	if len(notes) > 0 {
		note += "\n" + strings.Join(notes, "\n")
	}
	r := textResult(note)
	r.Content = append(r.Content, &mcp.ImageContent{Data: out, MIMEType: outMime})
	r.StructuredContent = map[string]any{"result": map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(out), "mimeType": outMime, "note": note}}
	return r, nil
}
