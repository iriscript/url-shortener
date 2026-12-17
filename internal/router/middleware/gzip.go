package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

var compressibleTypes = []string{"application/json", "text/html"}

var (
	gzipWriterPool = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}
	gzipReaderPool = sync.Pool{New: func() any { return new(gzip.Reader) }}
)

var emptyReader = strings.NewReader("")

// GzipMiddleware compresses responses and decompresses requests.
//
// A request body sent with Content-Encoding: gzip is decompressed transparently,
// so handlers always read plain bytes; a body that is not valid gzip aborts the
// request with 400.
//
// The response is compressed only when the client advertises Accept-Encoding:
// gzip and the response Content-Type starts with application/json or text/html.
// Plain-text answers — handler.URLHandler.Shorten among them — therefore always
// travel uncompressed. When a response is compressed, Content-Length is dropped
// and Content-Encoding: gzip and Vary: Accept-Encoding are set.
//
// Readers and writers are taken from pools, so the middleware adds no
// per-request allocation of a gzip stream.
func GzipMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.Contains(c.GetHeader("Content-Encoding"), "gzip") {
			gr := gzipReaderPool.Get().(*gzip.Reader)

			if err := gr.Reset(c.Request.Body); err != nil {
				gzipReaderPool.Put(gr)

				log.Warn().Err(err).Msg("gzip: failed to read compressed request body")
				c.AbortWithStatus(http.StatusBadRequest)

				return
			}

			defer func() {
				if err := gr.Close(); err != nil {
					log.Warn().Err(err).Msg("gzip: failed to close request body reader")
				}

				_ = gr.Reset(emptyReader)
				gzipReaderPool.Put(gr)
			}()

			c.Request.Body = gr
			c.Request.Header.Del("Content-Encoding")
			c.Request.ContentLength = -1
		}

		if !strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") {
			c.Next()
			return
		}

		cw := &compressWriter{ResponseWriter: c.Writer}
		defer cw.close()
		c.Writer = cw

		c.Next()
	}
}

type compressWriter struct {
	gin.ResponseWriter
	gz      *gzip.Writer
	decided bool
}

func (w *compressWriter) Write(data []byte) (int, error) {
	if w.shouldCompress() {
		return w.gz.Write(data)
	}

	return w.ResponseWriter.Write(data)
}

func (w *compressWriter) WriteString(s string) (int, error) {
	if w.shouldCompress() {
		return io.WriteString(w.gz, s)
	}

	return w.ResponseWriter.WriteString(s)
}

func (w *compressWriter) shouldCompress() bool {
	if w.decided {
		return w.gz != nil
	}
	w.decided = true

	contentType := w.Header().Get("Content-Type")
	for _, compressible := range compressibleTypes {
		if strings.HasPrefix(contentType, compressible) {
			w.Header().Del("Content-Length")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Add("Vary", "Accept-Encoding")

			w.gz = gzipWriterPool.Get().(*gzip.Writer)
			w.gz.Reset(w.ResponseWriter)

			return true
		}
	}

	return false
}

func (w *compressWriter) close() {
	if w.gz == nil {
		return
	}

	if err := w.gz.Close(); err != nil {
		log.Error().Err(err).Msg("gzip: failed to close gzip writer")
	}

	w.gz.Reset(io.Discard)
	gzipWriterPool.Put(w.gz)
	w.gz = nil
}
