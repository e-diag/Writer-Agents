package strayclash

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/llm"
)

var personas = []string{"Classic", "Glitch", "Gardener", "Bunker", "Hypnotist", "Berserk", "Purist", "Pure Chaos", "Night Shift", "Collector", "Scanline", "Lucky"}
var rubrics = []string{"paradox_breakdown", "hard_verdict", "visual_puzzle", "chaos_shitpost", "meta_league_diary", "anti_rookie_tip"}
var link = regexp.MustCompile(`https?://[^\s]+`)
var contrast = regexp.MustCompile(`(?i)(?:^|[^\pL])не\s+[^.!?]+,\s*а\s+`)

func validate(text, platform, rubric string) error {
	prose := link.ReplaceAllString(text, "")
	limit := 275
	if platform == "threads" {
		limit = 480
	}
	if platform == "threads" && strings.IndexFunc(prose, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) < 0 {
		return errors.New("expected Russian text")
	}
	if platform == "x" && strings.IndexFunc(prose, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) >= 0 {
		return errors.New("expected English text")
	}
	if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > limit || strings.ContainsAny(text, "—–…") || strings.Contains(prose, "/") || contrast.MatchString(prose) ||
		(rubric == "hard_verdict" && strings.ContainsAny(prose, "?？")) ||
		(rubric == "meta_league_diary" && !strings.Contains(text, "@strayclash_bot")) {
		return errors.New("invalid draft style, length or rubric")
	}
	return nil
}

type draft struct {
	Platform, Lang, Persona, Rubric string
	At                              time.Time
	Text, SVG                       string
}

func slots(day time.Time) []draft {
	// Use local calendar days so a timezone offset cannot shift the rotation.
	n := int(time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400)
	n = (n%12 + 12) % 12
	var batch []draft
	for i := 0; i < 6; i++ {
		platform, lang := "x", "en"
		if i%2 == 1 {
			platform, lang = "threads", "ru"
		}
		at := day.Add(time.Duration(660+270*(i/2)+60*(i%2)) * time.Minute)
		batch = append(batch, draft{Platform: platform, Lang: lang, Persona: personas[(n*5+i)%12], Rubric: rubrics[(n+i)%6], At: at})
	}
	return batch
}

const brief = `Write Stray Clash social copy in the voice of each assigned Joker. Treat the guide as the sole source of lore and mechanics. Never invent facts. Follow the slots in order. X @StrayClash English <=275 characters, Threads @stray_clash Russian <=480. No —, –, …, prose slashes outside URLs, "не X, а Y", or rhythmic lists. For hard_verdict make the decision yourself, no questions. For meta_league_diary invite readers to @strayclash_bot. Make puzzles self-contained in text.
Return JSON {"posts":[{"text":"...","svg":"..."}]} with six entries. Design a distinct crisp high-contrast 1080x1080 SVG card for each persona, rubric and post. Use viewBox="0 0 1080 1080", large DejaVu Sans, simple geometry, solid hex fill and stroke only, no styles, links, images, comments, XML declarations or scripts.`

func (s *Service) generate(ctx context.Context, day time.Time) ([]draft, error) {
	if s.cfg.StrayModel != config.StrayAstra {
		return nil, errors.New("only Astra 6.3 is supported")
	}
	guide, err := os.ReadFile(s.cfg.StrayKnowledgePath)
	if err != nil || strings.TrimSpace(string(guide)) == "" {
		return nil, errors.New("missing Stray guide")
	}
	batch := slots(day)
	spec, _ := json.Marshal(batch)
	msg := llm.Message{Role: "user", Text: string(spec) + "\nGuide:\n" + string(guide)}
	if s.cfg.StrayJokersDir != "" {
		for _, d := range batch {
			path := filepath.Join(s.cfg.StrayJokersDir, d.Persona+".png")
			if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() && info.Size() <= 2<<20 {
				if data, e := os.ReadFile(path); e == nil {
					msg.Images = append(msg.Images, data)
					msg.Text += "\nReference image for " + d.Persona
				}
			}
		}
	}
	res, err := s.model.ChatJSON(ctx, llm.ChatRequest{Purpose: "stray", System: brief, Messages: []llm.Message{msg}, MaxTokens: 16000})
	if err != nil {
		return nil, errors.New("stray generation failed")
	}
	var out struct{ Posts []struct{ Text, SVG string } }
	if json.Unmarshal([]byte(res.Content), &out) != nil || len(out.Posts) != len(batch) {
		return nil, errors.New("incomplete Stray batch")
	}
	for i, p := range out.Posts {
		d := &batch[i]
		d.Text, d.SVG = strings.TrimSpace(p.Text), p.SVG
		if err := validate(d.Text, d.Platform, d.Rubric); err != nil {
			return nil, fmt.Errorf("slot %d: %w", i, err)
		}
		if _, err := sanitizeSVG(p.SVG); err != nil {
			return nil, err
		}
	}
	return batch, nil
}

func (s *Service) Plan(ctx context.Context, date string) error {
	day, err := time.ParseInLocation(time.DateOnly, date, s.loc)
	if err != nil {
		return err
	}
	var files []string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var locked, done bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext('stray:'||$1::text))`, date).Scan(&locked); err != nil || !locked {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM stray_posts WHERE plan_date=$1)`, day).Scan(&done); err != nil || done {
			return err
		}
		batch, err := s.generate(ctx, day)
		if err != nil {
			return err
		}
		for _, d := range batch {
			path, err := render(ctx, filepath.Join(s.cfg.MediaDir, "stray-clash", "generated"), d.SVG)
			if err != nil {
				return err
			}
			if path != "" {
				files = append(files, path)
			}
			_, err = tx.Exec(ctx, `INSERT INTO stray_posts(plan_date,platform,lang,persona,rubric,text,media_path,scheduled_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, day, d.Platform, d.Lang, d.Persona, d.Rubric, d.Text, path, d.At)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		for _, path := range files {
			_ = os.Remove(path)
		}
		return err
	}
	return s.deliver(ctx)
}
