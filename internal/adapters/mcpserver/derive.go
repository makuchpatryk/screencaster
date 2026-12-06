package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"screencaster/internal/app/derive"
)

// ---- mp4_to_gif, contact_sheet ----

type gifIn struct {
	Video     string   `json:"video" jsonschema:"path of the rendered MP4 relative to the project directory"`
	Width     *int     `json:"width,omitempty" jsonschema:"GIF width in px, 16 to 1920; default 800"`
	FPS       *int     `json:"fps,omitempty" jsonschema:"frames per second, 1 to 30; default 8"`
	Colors    *int     `json:"colors,omitempty" jsonschema:"palette size, 2 to 256; default 64"`
	MaxSizeMB *float64 `json:"maxSizeMB,omitempty" jsonschema:"fail, and delete the GIF, when it is bigger than this"`
	Start     *float64 `json:"start,omitempty" jsonschema:"first second of the segment; default the start"`
	End       *float64 `json:"end,omitempty" jsonschema:"last second of the segment; default the end"`
}

type gifOut struct {
	Path  string `json:"path"` // relative to the project directory
	Bytes int64  `json:"bytes"`
}

func (h handlers) mp4ToGIF(ctx context.Context, _ *mcp.CallToolRequest, in gifIn) (*mcp.CallToolResult, gifOut, error) {
	res, err := h.Derive.GIF(ctx, derive.GIFRequest{
		Video: in.Video, Width: in.Width, FPS: in.FPS, Colors: in.Colors, MaxSizeMB: in.MaxSizeMB, Start: in.Start, End: in.End,
	})
	if err != nil {
		return nil, gifOut{}, err
	}
	return nil, gifOut{Path: relativeOutput(h.WorkDir, res.Path), Bytes: res.Bytes}, nil
}

type sheetIn struct {
	Video string   `json:"video" jsonschema:"path of the rendered MP4 relative to the project directory"`
	Every *float64 `json:"every,omitempty" jsonschema:"seconds between frames, 0.5 to 600; default 5, or duration/12 for a long video"`
	Width *int     `json:"width,omitempty" jsonschema:"width of one frame in px, 160 to 960; default 480"`
	Cols  *int     `json:"cols,omitempty" jsonschema:"frames per row, 1 to 6; default 4"`
}

type sheetOut struct {
	Path       string    `json:"path"` // relative to the project directory
	Frames     int       `json:"frames"`
	Timestamps []float64 `json:"timestamps"` // seconds, one per frame
}

func (h handlers) contactSheet(ctx context.Context, _ *mcp.CallToolRequest, in sheetIn) (*mcp.CallToolResult, sheetOut, error) {
	res, err := h.Derive.Sheet(ctx, derive.SheetRequest{Video: in.Video, Every: in.Every, Width: in.Width, Cols: in.Cols})
	if err != nil {
		return nil, sheetOut{}, err
	}
	return nil, sheetOut{Path: relativeOutput(h.WorkDir, res.Path), Frames: res.Frames, Timestamps: res.Timestamps}, nil
}

// derivativesOut is get_options' view of the defaults, filled from the
// constants the tools use (decision 107).
type derivativesOut struct {
	GIF          gifDefaultsOut   `json:"gif"`
	ContactSheet sheetDefaultsOut `json:"contactSheet"`
}

type gifDefaultsOut struct {
	Width     int      `json:"width"`
	FPS       int      `json:"fps"`
	Colors    int      `json:"colors"`
	MaxSizeMB *float64 `json:"maxSizeMB"` // null: no limit unless asked
}

type sheetDefaultsOut struct {
	Every     float64 `json:"every"` // seconds, widened for a video over 60 s
	Width     int     `json:"width"`
	Cols      int     `json:"cols"`
	MaxFrames int     `json:"maxFrames"`
}

func derivatives() derivativesOut {
	return derivativesOut{
		GIF:          gifDefaultsOut{Width: derive.DefaultGIF.Width, FPS: derive.DefaultGIF.FPS, Colors: derive.DefaultGIF.Colors},
		ContactSheet: sheetDefaultsOut{Every: derive.DefaultSheet.Every, Width: derive.DefaultSheet.Width, Cols: derive.DefaultSheet.Cols, MaxFrames: derive.MaxFrames},
	}
}
