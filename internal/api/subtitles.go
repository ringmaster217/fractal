package api

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/delivery"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/subtitles"
)

// registerSubtitles registers the SubtitleTrack methods (#106-#115,
// #127-#136) and what serves their content (#187, #188, #194, #195).
func registerSubtitles(rt *Router, opts Options) {
	svc := opts.Subtitles
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	edit := Require(opts.Auth, fractalv1.Permission_METADATA_EDIT)
	for _, kind := range []struct {
		prefix, value string
		movie         bool
	}{{"/v1/movies/{movie}", "movie", true}, {"/v1/episodes/{episode}", "episode", false}} {
		item := func(r *http.Request) subtitles.Item {
			return subtitles.Item{ID: r.PathValue(kind.value), Movie: kind.movie}
		}
		tracks := kind.prefix + "/subtitles"
		one := tracks + "/{subtitle}"

		rt.Handle("POST", tracks, edit(Unary(NoBody,
			func(r *http.Request, _ *fractalv1.UploadSubtitleTrackRequest) (*fractalv1.SubtitleTrack, error) {
				req, file, err := readUpload(r)
				if err != nil {
					return nil, err
				}
				return svc.Upload(r.Context(), viewer(r), item(r), req, file)
			})), MaxBody(subtitles.MaxFile+1<<20))

		rt.Handle("GET", one, read(Unary(NoBody,
			func(r *http.Request, _ *fractalv1.GetSubtitleTrackRequest) (*fractalv1.SubtitleTrack, error) {
				return svc.Get(r.Context(), viewer(r), item(r), r.PathValue("subtitle"))
			})))

		rt.Handle("GET", tracks, read(Unary(NoBody,
			func(r *http.Request, req *fractalv1.ListSubtitleTracksRequest) (*fractalv1.ListSubtitleTracksResponse, error) {
				// The page token is for this item's list alone.
				req.ItemId = item(r).ID
				size, after, err := pageRequest(r, req.PageSize, req.PageToken)
				if err != nil {
					return nil, err
				}
				rows, next, total, err := svc.List(r.Context(), viewer(r), item(r), after, size)
				if err != nil {
					return nil, err
				}
				resp := &fractalv1.ListSubtitleTracksResponse{Subtitles: rows, TotalSize: proto.Int32(int32(total))}
				resp.NextPageToken, err = nextPageToken(r, next)
				return resp, err
			})))

		rt.Handle("PATCH", one, edit(Unary("subtitle",
			func(r *http.Request, req *fractalv1.UpdateSubtitleTrackRequest) (*fractalv1.SubtitleTrack, error) {
				return svc.Update(r.Context(), viewer(r), item(r), r.PathValue("subtitle"), req.Subtitle, req.UpdateMask)
			})))

		rt.Handle("DELETE", one, edit(Unary(NoBody,
			func(r *http.Request, req *fractalv1.DeleteSubtitleTrackRequest) (*emptypb.Empty, error) {
				return &emptypb.Empty{}, svc.Delete(r.Context(), viewer(r), item(r), r.PathValue("subtitle"), req.Etag)
			})))

		rt.Handle("POST", one+":resetTiming", edit(Unary(WholeBody,
			func(r *http.Request, _ *fractalv1.ResetSubtitleTimingRequest) (*fractalv1.SubtitleTrack, error) {
				return svc.ResetTiming(r.Context(), viewer(r), item(r), r.PathValue("subtitle"))
			})))

		rt.Handle("POST", kind.prefix+":extractEmbeddedSubtitles", edit(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.ExtractEmbeddedSubtitlesRequest) (*fractalv1.Operation, error) {
				return svc.ExtractEmbedded(r.Context(), auth.FromContext(r.Context()).UserID, viewer(r), item(r), req.StreamIndexes)
			})))

		rt.Handle("POST", one+":autoAlign", edit(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.AutoAlignSubtitleTrackRequest) (*fractalv1.Operation, error) {
				return svc.AutoAlign(r.Context(), auth.FromContext(r.Context()).UserID, viewer(r), item(r), r.PathValue("subtitle"),
					subtitles.AlignOptions{
						Apply: req.Apply, SearchWindow: req.SearchWindow.AsDuration(), AllowRate: req.AllowRateAdjustment,
						MinConfidence: req.MinConfidence,
					})
			})))

		rt.Handle("POST", kind.prefix+":alignSubtitles", edit(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.AlignSubtitlesRequest) (*fractalv1.Operation, error) {
				return svc.AlignAll(r.Context(), auth.FromContext(r.Context()).UserID, viewer(r), item(r), subtitles.AlignOptions{
					Apply: req.Apply, SearchWindow: req.SearchWindow.AsDuration(), AllowRate: req.AllowRateAdjustment,
					MinConfidence: req.MinConfidence,
				})
			})))

		rt.Handle("POST", kind.prefix+":generateSubtitles", edit(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.GenerateSubtitlesFromTranscriptRequest) (*fractalv1.SubtitleTrack, error) {
				return svc.Generate(r.Context(), viewer(r), item(r), req)
			})))

		if opts.Playback == nil {
			continue
		}
		rt.Handle("GET", one+"/content", deliver(opts.Playback, mediaRequest{item: kind.value},
			func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
				q := r.URL.Query()
				format := subtitles.Format(q.Get("format"))
				switch format {
				case "":
					format = subtitles.FormatWebVTT
				case subtitles.FormatWebVTT, subtitles.FormatSRT, subtitles.FormatOriginal:
				default:
					return served{}, apierr.InvalidField("format", "must be WEBVTT, SRT or ORIGINAL")
				}
				apply := true
				for _, name := range []string{"applyTiming", "apply_timing"} {
					if v := q.Get(name); v != "" {
						b, err := strconv.ParseBool(v)
						if err != nil {
							return served{}, apierr.InvalidField("applyTiming", "must be true or false")
						}
						apply = b
					}
				}
				return served{}, subtitleContent(w, r, svc, item(r), r.PathValue("subtitle"), format, apply)
			}), Bare())

		rt.Handle("GET", kind.prefix+"/dash/subtitles/{subtitle}.vtt", deliver(opts.Playback, mediaRequest{item: kind.value},
			func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
				return served{}, subtitleContent(w, r, svc, item(r), r.PathValue("subtitle"), subtitles.FormatWebVTT, true)
			}), Bare())
	}
}

func subtitleContent(w http.ResponseWriter, r *http.Request, svc *subtitles.Service, item subtitles.Item, id string,
	format subtitles.Format, applyTiming bool,
) error {
	content, err := svc.Content(r.Context(), item, id, format, applyTiming)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", content.Type)
	h.Set("Cache-Control", "private, max-age=60")
	h.Set("X-Content-Type-Options", "nosniff")
	// The text is someone's upload, and TTML is XML, which can hold scripts: no
	// browser is to run it as a page of this server.
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if format == subtitles.FormatOriginal {
		h.Set("Content-Disposition", "attachment")
	}
	http.ServeContent(w, r, "", content.Modified, bytes.NewReader(content.Data))
	return nil
}

// readUpload reads an upload in either form (spec section 6.2): multipart with
// a "metadata" and a "file" part, or JSON.
func readUpload(r *http.Request) (*fractalv1.UploadSubtitleTrackRequest, []byte, error) {
	req := &fractalv1.UploadSubtitleTrackRequest{}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(kind, "multipart/") {
		return req, nil, DecodeBody(r, req)
	}
	failed := func(err error) error {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return err // apierr.From makes it a 413
		}
		e := apierr.InvalidArgument("the multipart body cannot be read")
		e.Cause = err
		return e
	}
	if kind != "multipart/form-data" {
		return nil, nil, apierr.InvalidArgument("a multipart upload must be multipart/form-data")
	}
	parts, err := r.MultipartReader()
	if err != nil {
		return nil, nil, failed(err)
	}
	var metadata, file []byte
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, failed(err)
		}
		var into *[]byte
		switch part.FormName() {
		case "metadata":
			into = &metadata
		case "file":
			into = &file
		default:
			return nil, nil, apierr.InvalidArgument("the parts of an upload are metadata and file")
		}
		if *into != nil {
			return nil, nil, apierr.InvalidArgument("the part %s is given twice", part.FormName())
		}
		if *into, err = io.ReadAll(part); err != nil {
			return nil, nil, failed(err)
		}
	}
	switch {
	case metadata == nil:
		return nil, nil, apierr.InvalidField("metadata", "the part is required")
	case file == nil:
		return nil, nil, apierr.InvalidField("file", "the part is required")
	}
	if err := codec.Unmarshal(metadata, req); err != nil {
		return nil, nil, err
	}
	codec.ClearOutputOnly(req)
	return req, file, nil
}
