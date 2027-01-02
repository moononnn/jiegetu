package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"io"
	"math"
)

// 长图圆角输出不走「整张副本」：这里按行流式编码 PNG，只在四角小块的像素上按
// 与 applyScreenshotCorners 相同的公式改 alpha（不改内存里的原长图）。
// 字节口径对齐 Go 标准库 image/png 对 *image.NRGBA 的输出（同过滤/同 zlib 默认级别/同 IDAT 分块），
// 这样文件与剪贴板仍共用同一份规范 PNG 字节，且额外内存只有行缓冲（不随整图高度增长）。

const (
	streamFtNone    = 0
	streamFtSub     = 1
	streamFtUp      = 2
	streamFtAverage = 3
	streamFtPaeth   = 4
	streamNFilter   = 5
)

var streamPNGHeader = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

func streamAbs8(d uint8) int {
	if d < 128 {
		return int(d)
	}
	return 256 - int(d)
}

func streamPaeth(a, b, c uint8) uint8 {
	pc := int(c)
	pa := int(b) - pc
	pb := int(a) - pc
	pc = pa + pb
	if pa < 0 {
		pa = -pa
	}
	if pb < 0 {
		pb = -pb
	}
	if pc < 0 {
		pc = -pc
	}
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

// streamFilter 与标准库 image/png 的 filter 完全一致：按 Up/Paeth/None/Sub/Average 次序挑最优。
func streamFilter(cr *[streamNFilter][]byte, pr []byte, bpp int) int {
	cdat0 := cr[0][1:]
	cdat1 := cr[1][1:]
	cdat2 := cr[2][1:]
	cdat3 := cr[3][1:]
	cdat4 := cr[4][1:]
	pdat := pr[1:]
	n := len(cdat0)

	sum := 0
	for i := 0; i < n; i++ {
		cdat2[i] = cdat0[i] - pdat[i]
		sum += streamAbs8(cdat2[i])
	}
	best := sum
	filter := streamFtUp

	sum = 0
	for i := 0; i < bpp; i++ {
		cdat4[i] = cdat0[i] - pdat[i]
		sum += streamAbs8(cdat4[i])
	}
	for i := bpp; i < n; i++ {
		cdat4[i] = cdat0[i] - streamPaeth(cdat0[i-bpp], pdat[i], pdat[i-bpp])
		sum += streamAbs8(cdat4[i])
		if sum >= best {
			break
		}
	}
	if sum < best {
		best = sum
		filter = streamFtPaeth
	}

	sum = 0
	for i := 0; i < n; i++ {
		sum += streamAbs8(cdat0[i])
		if sum >= best {
			break
		}
	}
	if sum < best {
		best = sum
		filter = streamFtNone
	}

	sum = 0
	for i := 0; i < bpp; i++ {
		cdat1[i] = cdat0[i]
		sum += streamAbs8(cdat1[i])
	}
	for i := bpp; i < n; i++ {
		cdat1[i] = cdat0[i] - cdat0[i-bpp]
		sum += streamAbs8(cdat1[i])
		if sum >= best {
			break
		}
	}
	if sum < best {
		best = sum
		filter = streamFtSub
	}

	sum = 0
	for i := 0; i < bpp; i++ {
		cdat3[i] = cdat0[i] - pdat[i]/2
		sum += streamAbs8(cdat3[i])
	}
	for i := bpp; i < n; i++ {
		cdat3[i] = cdat0[i] - uint8((int(cdat0[i-bpp])+int(pdat[i]))/2)
		sum += streamAbs8(cdat3[i])
		if sum >= best {
			break
		}
	}
	if sum < best {
		filter = streamFtAverage
	}
	return filter
}

type streamChunkWriter struct {
	w      io.Writer
	header [8]byte
	footer [4]byte
	err    error
}

func (c *streamChunkWriter) Write(b []byte) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	n := uint32(len(b))
	if int(n) != len(b) {
		c.err = errors.New("png: IDAT chunk too large")
		return 0, c.err
	}
	binary.BigEndian.PutUint32(c.header[:4], n)
	copy(c.header[4:8], "IDAT")
	crc := crc32.NewIEEE()
	crc.Write(c.header[4:8])
	crc.Write(b)
	binary.BigEndian.PutUint32(c.footer[:4], crc.Sum32())
	if _, err := c.w.Write(c.header[:8]); err != nil {
		c.err = err
		return 0, err
	}
	if _, err := c.w.Write(b); err != nil {
		c.err = err
		return 0, err
	}
	if _, err := c.w.Write(c.footer[:4]); err != nil {
		c.err = err
		return 0, err
	}
	return len(b), nil
}

func streamWriteChunk(w io.Writer, data []byte, name string) error {
	var header [8]byte
	var footer [4]byte
	binary.BigEndian.PutUint32(header[:4], uint32(len(data)))
	copy(header[4:8], name)
	crc := crc32.NewIEEE()
	crc.Write(header[4:8])
	crc.Write(data)
	binary.BigEndian.PutUint32(footer[:4], crc.Sum32())
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	_, err := w.Write(footer[:])
	return err
}

// roundedCornerHits 预计算 min(24, 短边/30) 半径下 edge×edge 四角子采样命中数；只占至多 24×24 字节。
func roundedCornerHits(width, height int) (edge int, hits []byte) {
	radius := math.Min(24, math.Min(float64(width), float64(height))/30)
	radiusSquared := radius * radius
	edge = int(math.Ceil(radius))
	if edge < 1 {
		return 0, nil
	}
	hits = make([]byte, edge*edge)
	for y := 0; y < edge; y++ {
		for x := 0; x < edge; x++ {
			n := 0
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					dx := math.Max(0, radius-float64(x)-(float64(sx)+0.5)/4)
					dy := math.Max(0, radius-float64(y)-(float64(sy)+0.5)/4)
					if dx*dx+dy*dy <= radiusSquared {
						n++
					}
				}
			}
			hits[y*edge+x] = byte(n)
		}
	}
	return edge, hits
}

// applyRoundedRowCorners 把某一行四角小块的 alpha 按命中数折减（与 applyScreenshotCorners 公式一致），
// 只改传入的行缓冲（row 为宽×4 的连续 NRGBA 行）。
func applyRoundedRowCorners(row []byte, y, width, height, edge int, hits []byte) {
	if edge <= 0 || y < 0 || y >= height {
		return
	}
	topY := -1
	if y < edge {
		topY = y
	} else if y >= height-edge {
		topY = height - 1 - y
	}
	if topY < 0 || topY >= edge {
		return
	}
	for x := 0; x < edge && x < width; x++ {
		h := int(hits[topY*edge+x])
		if h == 16 {
			continue
		}
		cols := [2]int{x, width - 1 - x}
		for ci, col := range cols {
			if ci == 1 && cols[1] == cols[0] {
				break
			}
			if col < 0 || col >= width {
				continue
			}
			off := col * 4
			alpha := (int(row[off+3])*h + 8) / 16
			if alpha == 0 {
				row[off], row[off+1], row[off+2], row[off+3] = 0, 0, 0, 0
				continue
			}
			row[off+3] = byte(alpha)
		}
	}
}

// encodeRoundedPNG 把 NRGBA 长图按圆角四角规则流式编码为 PNG，不复制整图、不改源图片。
// 输出字节与「整张副本 applyScreenshotCorners 后 png.Encode」一致（测试逐字节比对）。
func encodeRoundedPNG(w io.Writer, src *image.NRGBA) error {
	b := src.Bounds()
	width, height := b.Dx(), b.Dy()
	if width <= 0 || height <= 0 {
		return errors.New("png: invalid image size")
	}
	edge, hits := roundedCornerHits(width, height)
	if edge == 0 {
		return encodePNG(w, src)
	}
	opaque := src.Opaque() && !roundedChangesAlpha(hits)
	colorType := byte(6) // truecolor+alpha
	bpp := 4
	if opaque {
		colorType = 2
		bpp = 3
	}
	rowBytes := width * bpp

	// 头部 + IHDR
	if _, err := w.Write(streamPNGHeader); err != nil {
		return err
	}
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(height))
	ihdr[8] = 8
	ihdr[9] = colorType
	ihdr[10], ihdr[11], ihdr[12] = 0, 0, 0
	if err := streamWriteChunk(w, ihdr[:], "IHDR"); err != nil {
		return err
	}

	chunks := &streamChunkWriter{w: w}
	bw := bufio.NewWriterSize(chunks, 1<<15)
	zw, err := zlib.NewWriterLevel(bw, zlib.DefaultCompression)
	if err != nil {
		return err
	}

	sz := 1 + rowBytes
	cr := [streamNFilter][]byte{}
	for i := range cr {
		cr[i] = make([]byte, sz)
		cr[i][0] = uint8(i)
	}
	pr := make([]byte, sz)
	rowBuf := make([]byte, width*4) // 读 NRGBA 源行；圆角修改只写在这里

	writeErr := func() error {
		for y := 0; y < height; y++ {
			srcOff := src.PixOffset(b.Min.X, b.Min.Y+y)
			srcRow := src.Pix[srcOff : srcOff+width*4]
			dst := cr[0][1:]
			copy(rowBuf, srcRow)
			if colorType == 6 {
				applyRoundedRowCorners(rowBuf, y, width, height, edge, hits)
				copy(dst, rowBuf)
			} else {
				for x := 0; x < width; x++ {
					di := x * 3
					si := x * 4
					dst[di], dst[di+1], dst[di+2] = rowBuf[si], rowBuf[si+1], rowBuf[si+2]
				}
			}
			f := streamFilter(&cr, pr, bpp)
			if _, err := zw.Write(cr[f]); err != nil {
				return err
			}
			pr, cr[0] = cr[0], pr
		}
		return zw.Close()
	}()
	if writeErr != nil {
		return writeErr
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	if chunks.err != nil {
		return chunks.err
	}
	var iend [0]byte
	if err := streamWriteChunk(w, iend[:], "IEND"); err != nil {
		return err
	}
	return nil
}

// roundedChangesAlpha 判断圆角处理会不会把任何像素的 alpha 改掉（全不透明源时用来选 PNG 色彩类型）。
func roundedChangesAlpha(hits []byte) bool {
	for _, h := range hits {
		if h != 16 {
			return true
		}
	}
	return false
}

// encodeLongOutputPNG 统一长图输出编码入口：不圆角走标准 NRGBA 路径；圆角走只读四角视图流式编码。
func encodeLongOutputPNG(long *image.NRGBA, rounded bool) ([]byte, error) {
	if long == nil {
		return nil, errors.New("没有长图")
	}
	if !rounded {
		return encodeImagePNG(long)
	}
	var buf bytes.Buffer
	if err := encodeRoundedPNG(&buf, long); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
