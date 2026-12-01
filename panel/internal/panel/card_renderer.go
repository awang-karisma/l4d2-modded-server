package panel

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"time"
	"unicode"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

type cardData struct {
	SteamID, Name, MapName                                 string
	StartedAt, Points, Common, Special, Headshots, Revives int64
}

// Noto Sans and Noto Sans CJK are distributed under the SIL Open Font License;
// the license texts are included alongside the fonts.
//
//go:embed assets/card/NotoSans-Regular.ttf
var cardRegular []byte

//go:embed assets/card/NotoSans-Bold.ttf
var cardBold []byte

//go:embed assets/card/NotoSansCJKsc-Regular.otf
var cardCJK []byte

var cardFonts struct {
	sync.Once
	regular, bold, cjk *opentype.Font
	err                error
}

func initCardFonts() {
	cardFonts.regular, cardFonts.err = opentype.Parse(cardRegular)
	if cardFonts.err != nil {
		return
	}
	cardFonts.bold, cardFonts.err = opentype.Parse(cardBold)
	if cardFonts.err != nil {
		return
	}
	cardFonts.cjk, cardFonts.err = opentype.Parse(cardCJK)
}

type cachedCard struct {
	key  [32]byte
	png  []byte
	etag string
}
type cardFlight struct {
	done chan struct{}
	png  []byte
	etag string
	err  error
}

var errCardBusy = errors.New("card renderer is busy")
var cards = struct {
	sync.Mutex
	entries map[[32]byte]*list.Element
	lru     *list.List
	flights map[[32]byte]*cardFlight
	slots   chan struct{}
	bytes   int
}{entries: make(map[[32]byte]*list.Element), lru: list.New(), flights: make(map[[32]byte]*cardFlight), slots: make(chan struct{}, 4)}

// renderPlayerCard returns immutable PNG bytes and a quoted, content-derived ETag.
func renderPlayerCard(data cardData) ([]byte, string, error) {
	avatar, digest := playerAvatars.get(data.SteamID)
	input, err := json.Marshal(struct {
		Data   cardData
		Avatar [32]byte
	}{data, digest})
	if err != nil {
		return nil, "", err
	}
	key := sha256.Sum256(input)
	cards.Lock()
	if e := cards.entries[key]; e != nil {
		cards.lru.MoveToFront(e)
		c := e.Value.(*cachedCard)
		cards.Unlock()
		return c.png, c.etag, nil
	}
	if f := cards.flights[key]; f != nil {
		cards.Unlock()
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-f.done:
			return f.png, f.etag, f.err
		case <-timer.C:
			return nil, "", errCardBusy
		}
	}
	select {
	case cards.slots <- struct{}{}:
	default:
		cards.Unlock()
		return nil, "", errCardBusy
	}
	defer func() { <-cards.slots }()
	f := &cardFlight{done: make(chan struct{})}
	cards.flights[key] = f
	cards.Unlock()
	f.png, f.err = drawPlayerCard(data, avatar)
	if f.err == nil {
		sum := sha256.Sum256(f.png)
		f.etag = "\"" + hex.EncodeToString(sum[:]) + "\""
	}
	cards.Lock()
	delete(cards.flights, key)
	if f.err == nil {
		e := cards.lru.PushFront(&cachedCard{key: key, png: f.png, etag: f.etag})
		cards.entries[key] = e
		cards.bytes += len(f.png)
		for cards.lru.Len() > 128 || cards.bytes > 16<<20 {
			old := cards.lru.Back()
			c := old.Value.(*cachedCard)
			cards.bytes -= len(c.png)
			delete(cards.entries, c.key)
			cards.lru.Remove(old)
		}
	}
	close(f.done)
	cards.Unlock()
	return f.png, f.etag, f.err
}

type cardFace struct{ face, fallback font.Face }

func newCardFace(size float64, bold bool) (cardFace, error) {
	f := cardFonts.regular
	if bold {
		f = cardFonts.bold
	}
	primary, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return cardFace{}, err
	}
	fallback, err := opentype.NewFace(cardFonts.cjk, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		primary.Close()
		return cardFace{}, err
	}
	return cardFace{primary, fallback}, nil
}
func (f cardFace) close() { f.face.Close(); f.fallback.Close() }
func (f cardFace) glyph(r rune) (font.Face, rune) {
	if _, ok := f.face.GlyphAdvance(r); ok {
		return f.face, r
	}
	if _, ok := f.fallback.GlyphAdvance(r); ok {
		return f.fallback, r
	}
	return f.face, '�'
}
func (f cardFace) text(dst draw.Image, x, baseline, width int, text string, col color.Color) {
	// Render and measure using the same per-glyph fallback, clipping with an ellipsis.
	type glyph struct {
		face    font.Face
		r       rune
		advance fixed.Int26_6
	}
	glyphs := make([]glyph, 0, 128)
	var total fixed.Int26_6
	limit := fixed.I(width)
	truncated := false
	for _, r := range text {
		if unicode.IsControl(r) {
			r = ' '
		}
		face, r := f.glyph(r)
		a, _ := face.GlyphAdvance(r)
		if len(glyphs) >= 512 || total+a > limit {
			truncated = true
			break
		}
		glyphs = append(glyphs, glyph{face, r, a})
		total += a
	}
	if truncated {
		face, r := f.glyph('…')
		a, _ := face.GlyphAdvance(r)
		for len(glyphs) > 0 && total+a > limit {
			total -= glyphs[len(glyphs)-1].advance
			glyphs = glyphs[:len(glyphs)-1]
		}
		if a <= limit {
			glyphs = append(glyphs, glyph{face, r, a})
		}
	}
	dot := fixed.Point26_6{X: fixed.I(x), Y: fixed.I(baseline)}
	src := image.NewUniform(col)
	for _, g := range glyphs {
		d := font.Drawer{Dst: dst, Src: src, Face: g.face, Dot: dot}
		d.DrawString(string(g.r))
		dot.X += g.advance
	}
}

func drawPlayerCard(data cardData, avatar image.Image) ([]byte, error) {
	cardFonts.Do(initCardFonts)
	if cardFonts.err != nil {
		return nil, cardFonts.err
	}
	regular, err := newCardFace(20, false)
	if err != nil {
		return nil, err
	}
	defer regular.close()
	small, err := newCardFace(16, false)
	if err != nil {
		return nil, err
	}
	defer small.close()
	name, err := newCardFace(42, true)
	if err != nil {
		return nil, err
	}
	defer name.close()
	stat, err := newCardFace(34, true)
	if err != nil {
		return nil, err
	}
	defer stat.close()
	title, err := newCardFace(25, true)
	if err != nil {
		return nil, err
	}
	defer title.close()
	img := image.NewRGBA(image.Rect(0, 0, 1200, 630))
	fill := func(r image.Rectangle, c color.Color) {
		draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
	}
	base := color.RGBA{23, 27, 27, 255}
	light := color.RGBA{235, 241, 234, 255}
	muted := color.RGBA{177, 196, 181, 255}
	accent := color.RGBA{151, 198, 163, 255}
	fill(img.Bounds(), base)
	// Original, deterministic topographic linework rather than a remote image.
	for y := range 630 {
		for x := range 1200 {
			v := ((x*13 + y*7 + (x*y)/93) % 211)
			if x > 710 && (v == 0 || v == 1) {
				img.SetRGBA(x, y, color.RGBA{36, 49, 42, 255})
			}
		}
	}
	fill(image.Rect(0, 0, 1200, 9), accent)
	fill(image.Rect(52, 78, 58, 212), accent)
	typ := "LIFETIME RECORD"
	sub := "ALL MAPS · TOTALS"
	if data.MapName != "" {
		typ = "MAP RECORD"
		sub = data.MapName
	}
	title.text(img, 82, 105, 850, typ, light)
	regular.text(img, 82, 143, 500, sub, muted)
	if data.MapName != "" {
		regular.text(img, 650, 143, 460, strings.ToUpper(time.Unix(data.StartedAt, 0).UTC().Format("02 Jan 2006, 15:04 UTC")), muted)
	}
	// The fallback is a locally drawn neutral silhouette, not a network dependency.
	av := image.Rect(82, 184, 192, 294)
	fill(av, color.RGBA{55, 71, 60, 255})
	if avatar != nil {
		xdraw.ApproxBiLinear.Scale(img, av, avatar, avatar.Bounds(), draw.Over, nil)
	} else {
		fill(image.Rect(121, 206, 153, 239), muted)
		fill(image.Rect(108, 246, 166, 274), muted)
	}
	name.text(img, 222, 235, 875, data.Name, light)
	small.text(img, 224, 275, 800, "STEAM  "+data.SteamID, muted)
	fill(image.Rect(82, 334, 1118, 335), color.RGBA{62, 79, 67, 255})
	labels := []string{"POINTS", "COMMON KILLS", "SPECIAL KILLS", "HEADSHOTS", "REVIVES"}
	values := []int64{data.Points, data.Common, data.Special, data.Headshots, data.Revives}
	for i := range labels {
		x := 82 + i*210
		small.text(img, x, 390, 195, labels[i], muted)
		stat.text(img, x, 440, 195, fmt.Sprintf("%d", values[i]), light)
	}
	fill(image.Rect(82, 523, 1118, 524), color.RGBA{62, 79, 67, 255})
	small.text(img, 82, 566, 720, "LEFT 4 DEAD 2  /  SURVIVOR STATISTICS", muted)
	small.text(img, 940, 566, 180, "PLAYER CARD", accent)
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
