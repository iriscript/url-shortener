// Package middleware holds the gin middleware the URL shortener puts in front of
// its handlers: request logging, transparent gzip of requests and responses, and
// cookie-based user identification.
//
// router.NewRouter applies them in the order LogMiddleware, GzipMiddleware,
// AuthMiddleware, so a handler always sees a decompressed body and an already
// resolved user.
package middleware
