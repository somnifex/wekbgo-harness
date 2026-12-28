// Package filetransport streams already-authorized files. It performs no
// resource lookup or permission inference; callers own those boundaries.
package filetransport

import (
	"github.com/somnifex/wekbgo/internal/utils/textencoding"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	secutils "github.com/somnifex/wekbgo/internal/utils"
)

// Options defines response metadata for an already-authorized reader.
type Options struct {
	Filename     string
	Download     bool
	DecodeText   bool
	ContentType  string
	Disposition  string
	CacheControl string
	Size         int64
}

// Serve closes reader on every path. Seekable backends support standard Range
// and HEAD via ServeContent; streaming-only backends return the full response
// without buffering the object just to implement seeking (RFC 9110 section 14.2).
func Serve(w http.ResponseWriter, r *http.Request, reader io.ReadCloser, options Options) error {
	defer reader.Close()
	var body io.Reader = reader
	if options.DecodeText && !options.Download && strings.EqualFold(filepath.Ext(options.Filename), ".txt") {
		var cleanup func()
		var err error
		body, cleanup, err = previewText(r, reader)
		if err != nil {
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			return err
		}
		defer cleanup()
		w.Header().Del("Content-Length")
		options.Size = 0
		options.ContentType = "text/plain; charset=utf-8"
	}
	contentType, inline := secutils.SafeContentTypeByFilename(options.Filename)
	if options.Download {
		inline = false
	}
	if options.ContentType != "" {
		contentType = options.ContentType
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	if options.Disposition != "" {
		w.Header().Set("Content-Disposition", options.Disposition)
	} else if options.Filename != "" {
		w.Header().Set("Content-Disposition",
			mime.FormatMediaType(disposition,
				map[string]string{"filename": filepath.Base(options.Filename)}))
	} else {
		w.Header().Set("Content-Disposition", disposition)
	}
	if options.CacheControl != "" {
		w.Header().Set("Cache-Control", options.CacheControl)
	}
	if seeker, ok := body.(io.ReadSeeker); ok {
		http.ServeContent(w, r, options.Filename, time.Time{}, seeker)
		return nil
	}
	w.Header().Set("Accept-Ranges", "none")
	if options.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(options.Size, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return nil
	}
	_, err := io.Copy(w, body)
	return err
}

// Range offsets must refer to UTF-8 bytes. Stream-only backends keep their
// original response semantics even when detection needs a seekable copy.
func previewText(r *http.Request, reader io.Reader) (body io.Reader, cleanup func(), err error) {
	var temp *os.File
	cleanup = func() {
		if temp != nil {
			temp.Close()
			os.Remove(temp.Name())
		}
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	spool := func(src io.Reader) error {
		temp, err = os.CreateTemp("", "wekbgo-text-*")
		if err != nil {
			return err
		}
		if _, err = io.Copy(temp, src); err != nil {
			return err
		}
		_, err = temp.Seek(0, io.SeekStart)
		return err
	}
	source, seekable := reader.(io.ReadSeeker)
	if !seekable {
		if err = spool(reader); err != nil {
			return
		}
		source = temp
	}
	var converted bool
	body, converted, err = textencoding.NewReader(r.Context(), source)
	if err != nil {
		return
	}
	if !seekable {
		body = struct{ io.Reader }{body}
		return
	}
	if !converted {
		body = source
		return
	}
	if err = spool(body); err == nil {
		body = temp
	}
	return
}
