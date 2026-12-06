package wire

import (
	"context"
	"errors"
	"time"

	"screencaster/internal/adapters/assembler"
	"screencaster/internal/adapters/browser"
	"screencaster/internal/app/derive"
	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/recorder"
	"screencaster/internal/domain/shooter"
)

// The adapters below map the renderer's port types onto the tool wrappers,
// field by field, so app/renderer names no tool package (ARCHITECTURE §3).

// recorderPort is renderer.Recorder over domain/recorder.
type recorderPort struct{ rec recorder.Recorder }

func (p recorderPort) Record(ctx context.Context, r renderer.RecordRequest) (renderer.Recording, error) {
	out, err := p.rec.Record(ctx, recordInput(r))
	if err != nil {
		return renderer.Recording{}, err
	}
	return recording(out), nil
}

// recording maps the recorder's output, its cuts included, field by field.
func recording(out recorder.Output) renderer.Recording {
	rec := renderer.Recording{Video: out.WebmPath, Offsets: out.Offsets}
	for _, c := range out.Cuts {
		rec.Cuts = append(rec.Cuts, renderer.Cut{Start: c.Start, End: c.End})
	}
	return rec
}

func recordInput(r renderer.RecordRequest) recorder.Input {
	return recorder.Input{
		Steps:        r.Steps,
		Clips:        r.Clips,
		Lang:         r.Lang,
		Dir:          r.Dir,
		StorageState: r.StorageState,
		HTTP:         r.HTTP,
		StartImage:   r.StartImage,
		OnStep:       r.OnStep,
	}
}

// shooterPort is renderer.Shooter over domain/shooter.
type shooterPort struct{ sh shooter.Shooter }

func (p shooterPort) Shoot(ctx context.Context, r renderer.ShootRequest) ([]string, error) {
	return p.sh.Shoot(ctx, shootInput(r))
}

func shootInput(r renderer.ShootRequest) shooter.Input {
	return shooter.Input{
		Steps:        r.Steps,
		Dir:          r.Dir,
		StorageState: r.StorageState,
		HTTP:         r.HTTP,
		OnStep:       r.OnStep,
	}
}

// assemblerPort is renderer.Assembler over adapters/assembler.
type assemblerPort struct{ ffmpeg assembler.FFmpeg }

func (p assemblerPort) Assemble(ctx context.Context, r renderer.AssembleRequest) (renderer.Assembly, error) {
	out, err := p.ffmpeg.Assemble(ctx, assembleInput(r))
	if errors.Is(err, assembler.ErrNoMarker) {
		return renderer.Assembly{}, renderer.ErrNoMarker
	}
	if err != nil {
		return renderer.Assembly{}, err
	}
	return renderer.Assembly{DurationMs: out.DurationMs, MarkerEnd: out.MarkerEnd}, nil
}

func assembleInput(r renderer.AssembleRequest) assembler.Input {
	in := assembler.Input{
		Webm:    r.Video,
		NoAudio: r.NoAudio,
		Intro:   still(r.Intro),
		Outro:   still(r.Outro),
		Subs:    subs(r.Subs),
		Title:   r.Title,
		Comment: r.Comment,
		Out:     r.Out,
	}
	for _, c := range r.Clips {
		in.Clips = append(in.Clips, assembler.Clip{Path: c.Path, Offset: c.Offset})
	}
	for _, c := range r.Cuts {
		in.Cuts = append(in.Cuts, assembler.Cut{Start: c.Start, End: c.End})
	}
	return in
}

// subs maps the subtitle track; nil (no track) stays nil (FR-021).
func subs(s *renderer.SubsTrack) *assembler.Subs {
	if s == nil {
		return nil
	}
	return &assembler.Subs{Path: s.Path, Lang: s.Lang}
}

// still maps a card picture; nil (card off) stays nil.
func still(s *renderer.Still) *assembler.Still {
	if s == nil {
		return nil
	}
	return &assembler.Still{Path: s.Path, Duration: s.Duration}
}

// cardsPort is renderer.Cards over the real browser.
type cardsPort struct{}

func (cardsPort) Screenshot(ctx context.Context, shots []renderer.Shot) error {
	bs := make([]browser.Shot, len(shots))
	for i, s := range shots {
		bs[i] = browser.Shot{HTML: s.HTML, Out: s.Out}
	}
	return launcher().Screenshot(ctx, bs)
}

// derivePort is derive.Encoder over adapters/assembler.
type derivePort struct{ ffmpeg assembler.FFmpeg }

func (p derivePort) Duration(ctx context.Context, video string) (time.Duration, error) {
	return p.ffmpeg.Duration(ctx, video)
}

func (p derivePort) GIF(ctx context.Context, j derive.GIFJob) error {
	return p.ffmpeg.GIF(ctx, assembler.GIFInput{
		Video: j.Video, Out: j.Out, Start: j.Start, Length: j.Length, Width: j.Width, FPS: j.FPS, Colors: j.Colors,
	})
}

func (p derivePort) Sheet(ctx context.Context, j derive.SheetJob) error {
	return p.ffmpeg.Sheet(ctx, assembler.SheetInput{
		Video: j.Video, Out: j.Out, Every: j.Every, Frames: j.Frames, Width: j.Width, Cols: j.Cols, Rows: j.Rows,
	})
}
