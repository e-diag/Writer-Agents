package ops

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/timofey/newsroom/internal/config"
	"github.com/timofey/newsroom/internal/testdb"
)

func TestStrayMediaRetention(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{MediaDir: dir, StrayXTokensPath: filepath.Join(dir, "tokens"), StrayKnowledgePath: filepath.Join(dir, "guide"), StrayJokersDir: filepath.Join(dir, "jokers")}
	require.NoError(t, os.Mkdir(cfg.StrayJokersDir, 0700))
	o := Ops{Pool: testdb.Open(t), Cfg: cfg, Log: slog.Default()}
	pending := filepath.Join(dir, "pending.png")
	unused := filepath.Join(dir, "unused.png")
	keep := []string{cfg.StrayXTokensPath, cfg.StrayKnowledgePath, filepath.Join(cfg.StrayJokersDir, "Classic.png"), pending}
	for _, path := range append(keep, unused) {
		require.NoError(t, os.WriteFile(path, nil, 0600))
	}
	_, err := o.Pool.Exec(t.Context(), `INSERT INTO stray_posts(plan_date,platform,lang,persona,rubric,text,media_path,scheduled_at) VALUES(current_date,'x','en','Classic','hard_verdict','play',$1,now())`, pending)
	require.NoError(t, err)
	o.cleanupMedia(t.Context(), -time.Hour)
	for _, path := range keep {
		require.FileExists(t, path)
	}
	require.NoFileExists(t, unused)
}
