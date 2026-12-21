package strayclash

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var elements = regexp.MustCompile("^(svg|g|rect|circle|ellipse|line|polyline|polygon|path|text|tspan)$")
var attributes = regexp.MustCompile("^(viewBox|width|height|x|y|rx|ry|cx|cy|r|x1|x2|y1|y2|d|points|font-size|font-family|font-weight|text-anchor|stroke|stroke-width|stroke-linecap|stroke-linejoin|opacity|fill|fill-opacity|stroke-opacity|transform)$")
var paint = regexp.MustCompile("^(#[A-Fa-f0-9]{3,8}|[a-zA-Z]+)$")

// Only inline geometry, plain text and solid colors reach librsvg.
func sanitizeSVG(src string) ([]byte, error) {
	bad := errors.New("unsafe or malformed Stray SVG")
	if len(src) > 128<<10 {
		return nil, bad
	}
	d := xml.NewDecoder(strings.NewReader(src))
	depth, roots := 0, 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, bad
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				if v.Name.Local != "svg" {
					return nil, bad
				}
			}
			depth++
			if depth > 32 || !elements.MatchString(v.Name.Local) || (v.Name.Space != "" && v.Name.Space != "http://www.w3.org/2000/svg") {
				return nil, bad
			}
			for _, a := range v.Attr {
				k := a.Name.Local
				if k == "xmlns" && a.Name.Space == "" && a.Value == "http://www.w3.org/2000/svg" {
					continue
				}
				if a.Name.Space != "" || !attributes.MatchString(k) || ((k == "fill" || k == "stroke") && !paint.MatchString(a.Value)) {
					return nil, bad
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(v)) != "" {
				return nil, bad
			}
		default:
			return nil, bad
		}
	}
	if roots != 1 || depth != 0 {
		return nil, bad
	}
	return []byte(src), nil
}

func render(ctx context.Context, dir, src string) (string, error) {
	data, err := sanitizeSVG(src)
	if err != nil {
		return "", err
	}
	bin, err := exec.LookPath("rsvg-convert")
	if err != nil {
		return "", nil
	}
	if err = os.MkdirAll(dir, 0750); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Clean(dir), "card-*.png")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-w", "1080", "-h", "1080")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = f
	err = cmd.Run()
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
