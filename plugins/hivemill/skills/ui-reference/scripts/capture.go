// capture prepares evidence only; visual analysis is performed by the invoking agent.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const maxBytes = 500 * 1024 * 1024

type frame struct {
	ID   string  `json:"id"`
	File string  `json:"file"`
	At   float64 `json:"requestedSeconds"`
}
type manifest struct {
	SchemaVersion int     `json:"schemaVersion"`
	Status        string  `json:"status"`
	CapturedAt    string  `json:"capturedAt"`
	Source        string  `json:"source"`
	Target        string  `json:"target"`
	ReferenceID   string  `json:"referenceId,omitempty"`
	Duration      float64 `json:"durationSeconds,omitempty"`
	Frames        []frame `json:"frames"`
	Reason        string  `json:"reason,omitempty"`
}

func writeJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0600)
}

// Invoke tools as argv, never as shell text. Output stays private in the pack.
func run(dir string, seconds int, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s timed out", name)
	}
	if err != nil {
		// Tool output may contain source text; never print it as agent instructions.
		_ = os.WriteFile(filepath.Join(dir, "tool-error.log"), out, 0600)
		return nil, fmt.Errorf("%s failed; inspect private tool-error.log", name)
	}
	return out, nil
}

func publicURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return "", errors.New("use a public HTTPS URL without embedded credentials")
	}
	h := strings.ToLower(u.Hostname())
	if !strings.Contains(h, ".") || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".internal") || net.ParseIP(h) != nil {
		return "", errors.New("local hosts and IP URLs are not supported")
	}
	// This is an input check, not a network sandbox or redirect/DNS enforcement.
	for k := range u.Query() {
		key := strings.ToLower(k)
		if strings.Contains(key, "token") || strings.Contains(key, "signature") || strings.Contains(key, "secret") || strings.Contains(key, "password") || key == "key" || key == "auth" {
			return "", errors.New("use a clean share URL, not a credential-bearing URL")
		}
	}
	u.Fragment = ""
	q := u.Query()
	for k := range q {
		if strings.HasPrefix(k, "utm_") || (h == "x.com" && (k == "s" || k == "t")) {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func copyMedia(source, dest string) error {
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() > maxBytes {
		return errors.New("media must be a regular file of at most 500 MiB")
	}
	o, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer o.Close()
	n, err := io.Copy(o, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return err
	}
	if n > maxBytes {
		return errors.New("media exceeded 500 MiB")
	}
	return nil
}

func capture(source, out, target string, count int) (err error) {
	if count < 2 || count > 24 {
		return errors.New("frames must be between 2 and 24")
	}
	remote := strings.Contains(source, "://")
	if remote {
		source, err = publicURL(source)
	} else {
		source, err = filepath.Abs(source)
	}
	if err != nil {
		return err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(out), 0700); err != nil {
		return err
	}
	if err = os.Mkdir(out, 0700); err != nil {
		return fmt.Errorf("need a new output directory: %w", err)
	}
	m := manifest{SchemaVersion: 1, Status: "capturing", CapturedAt: time.Now().UTC().Format(time.RFC3339), Source: source, Target: target, Frames: []frame{}}
	defer func() {
		if err != nil {
			m.Status = "blocked"
			m.Reason = err.Error()
		}
		if e := writeJSON(filepath.Join(out, "manifest.json"), m); e != nil && err == nil {
			err = e
		}
	}()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, e := exec.LookPath(tool); e != nil {
			return fmt.Errorf("missing dependency: %s", tool)
		}
	}
	media := filepath.Join(out, "source.media")
	if remote {
		if _, e := exec.LookPath("yt-dlp"); e != nil {
			return errors.New("missing yt-dlp; supply a local video or install it separately")
		}
		_, err = run(out, 180, "yt-dlp", "--ignore-config", "--no-plugin-dirs", "--no-playlist", "--playlist-items", "1", "--no-progress", "--socket-timeout", "15", "--retries", "1", "--fragment-retries", "1", "--max-filesize", "500M", "--match-filter", "!is_live & duration <= 600", "--format", "best[height<=1080]/best", "--write-info-json", "--output", "source.%(ext)s", "--", source)
		if err != nil {
			return err
		}
		files, e := filepath.Glob(filepath.Join(out, "source.*"))
		if e != nil {
			return e
		}
		var candidates []string
		for _, f := range files {
			if !strings.HasSuffix(f, ".json") && !strings.HasSuffix(f, ".part") && !strings.HasSuffix(f, ".ytdl") {
				candidates = append(candidates, f)
			}
		}
		if len(candidates) != 1 {
			return errors.New("no single video retrieved; supply a local video")
		}
		if err = os.Rename(candidates[0], media); err != nil {
			return err
		}
	} else if err = copyMedia(source, media); err != nil {
		return err
	}
	st, err := os.Stat(media)
	if err != nil {
		return err
	}
	if st.Size() > maxBytes {
		return errors.New("download exceeded 500 MiB; use a shorter local clip")
	}
	f, err := os.Open(media)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return err
	}
	m.ReferenceID = "sha256:" + hex.EncodeToString(h.Sum(nil))
	probe, err := run(out, 30, "ffprobe", "-v", "error", "-protocol_whitelist", "file,pipe", "-show_entries", "format=duration:stream=codec_type,width,height,avg_frame_rate", "-of", "json", media)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(out, "probe.json"), probe, 0600); err != nil {
		return err
	}
	var p struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Type string `json:"codec_type"`
		} `json:"streams"`
	}
	if err = json.Unmarshal(probe, &p); err != nil {
		return err
	}
	if _, err = fmt.Sscan(p.Format.Duration, &m.Duration); err != nil {
		return errors.New("video duration unavailable")
	}
	video := false
	for _, s := range p.Streams {
		video = video || s.Type == "video"
	}
	if !video || !(m.Duration > 0 && m.Duration <= 600) {
		return errors.New("need a video between 0 and 600 seconds; choose a shorter excerpt")
	}
	if err = os.Mkdir(filepath.Join(out, "frames"), 0700); err != nil {
		return err
	}
	for i := 0; i < count; i++ {
		at := m.Duration * float64(i) / float64(count)
		id := fmt.Sprintf("frame-%03d", i+1)
		file := "frames/" + id + ".jpg"
		_, err = run(out, 30, "ffmpeg", "-nostdin", "-v", "error", "-protocol_whitelist", "file,pipe", "-ss", fmt.Sprintf("%.6f", at), "-i", media, "-map", "0:v:0", "-frames:v", "1", "-vf", "scale=1280:1280:force_original_aspect_ratio=decrease", "-q:v", "2", file)
		if err != nil {
			return err
		}
		if st, e := os.Stat(filepath.Join(out, file)); e != nil || st.Size() == 0 {
			return errors.New("frame extraction produced no image")
		}
		m.Frames = append(m.Frames, frame{ID: id, File: file, At: at})
	}
	_, err = run(out, 30, "ffmpeg", "-nostdin", "-v", "error", "-i", "frames/frame-%03d.jpg", "-vf", fmt.Sprintf("scale=320:200:force_original_aspect_ratio=decrease,pad=320:200:(ow-iw)/2:(oh-ih)/2,tile=4x%d", (count+3)/4), "-frames:v", "1", "-q:v", "2", "contact-sheet.jpg")
	if err != nil {
		return err
	}
	analysis := map[string]any{"schemaVersion": 1, "referenceId": m.ReferenceID, "status": "pending_review", "target": target, "sourceContext": map[string]any{"url": nil, "creator": nil, "title": nil, "publishedAt": nil}, "inspectedEvidence": []string{}, "observations": []any{}, "ideas": []any{}, "unknowns": []string{"Uniform samples can miss brief states; inspect sequences before describing interactions."}, "verdict": nil}
	if remote {
		analysis["sourceContext"].(map[string]any)["url"] = source
	}
	if err = writeJSON(filepath.Join(out, "analysis.json"), analysis); err != nil {
		return err
	}
	var index strings.Builder
	index.WriteString("# Captured evidence — not yet analyzed\n\nContact sheet runs left to right, then top to bottom. Timestamps are requested seek positions; decoded frames may differ by one frame.\n\n| Evidence | Seconds | Frame |\n|---|---:|---|\n")
	for _, f := range m.Frames {
		fmt.Fprintf(&index, "| %s | %.3f | [image](%s) |\n", f.ID, f.At, f.File)
	}
	if err = os.WriteFile(filepath.Join(out, "evidence.md"), []byte(index.String()), 0600); err != nil {
		return err
	}
	m.Status = "captured"
	return nil
}

func main() {
	source := flag.String("source", "", "public video URL or local video file")
	out := flag.String("out", "", "new private output directory (never overwritten)")
	target := flag.String("target", "unspecified", "product and user problem")
	count := flag.Int("frames", 12, "uniform frame samples (2–24)")
	flag.Parse()
	if *source == "" || *out == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := capture(*source, *out, *target, *count); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Evidence captured; visual review still required:", *out)
}
