// Package router wires the HTTP handlers of the URL shortener to their routes
// and puts the middleware chain in front of them.
//
// The package depends on the handlers through the narrow [URLHandler] and
// [PingHandler] interfaces rather than on the handler package itself, so the
// routing table can be built over test doubles.
package router

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/iriscript/url-shortener/internal/config"
	"github.com/iriscript/url-shortener/internal/router/middleware"
)

// URLHandler is the set of short-link handlers the router mounts. It is
// implemented by *handler.URLHandler.
type URLHandler interface {
	Shorten(c *gin.Context)
	ShortenJSON(c *gin.Context)
	ShortenBatch(c *gin.Context)
	Redirect(c *gin.Context)
	UserURLs(c *gin.Context)
	DeleteUserURLs(c *gin.Context)
}

// PingHandler is the health-check handler the router mounts. It is implemented
// by *handler.PingHandler.
type PingHandler interface {
	Ping(c *gin.Context)
}

// NewRouter builds the service router: a gin engine in release mode with the
// middleware chain gin.Recovery, middleware.LogMiddleware,
// middleware.GzipMiddleware and middleware.AuthMiddleware — applied in that
// order — and the routes
//
//	POST   /                    create a short link from a plain-text body
//	POST   /api/shorten         create a short link from JSON
//	POST   /api/shorten/batch   create many short links at once
//	GET    /api/user/urls       list the links of the current user
//	DELETE /api/user/urls       delete links of the current user
//	GET    /ping                database health check
//	GET    /{id}                follow a short link
//
// auth.SecretKey signs the cookie middleware.AuthMiddleware issues. The result
// is a plain http.Handler, so it can be served by server.Server or wrapped in
// httptest.NewServer.
func NewRouter(h URLHandler, p PingHandler, auth config.AuthConfig) http.Handler {
	gin.SetMode(gin.ReleaseMode)

	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(middleware.LogMiddleware())
	router.Use(middleware.GzipMiddleware())
	router.Use(middleware.AuthMiddleware(auth.SecretKey))
	router.POST("/", h.Shorten)
	router.POST("/api/shorten", h.ShortenJSON)
	router.POST("/api/shorten/batch", h.ShortenBatch)
	router.GET("/api/user/urls", h.UserURLs)
	router.DELETE("/api/user/urls", h.DeleteUserURLs)
	router.GET("/ping", p.Ping)
	router.GET("/:id", h.Redirect)
	return router
}
