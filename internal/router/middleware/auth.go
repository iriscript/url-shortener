package middleware

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/iriscript/url-shortener/internal/auth"
	"github.com/rs/zerolog/log"
)

const (
	authCookieName = "auth"
	authCookieTTL  = 30 * 24 * time.Hour
)

type contextKey string

const (
	contextUserID        contextKey = "userID"
	contextAuthenticated contextKey = "authenticated"
)

var (
	keyUserID        any = contextUserID
	keyAuthenticated any = contextAuthenticated
)

// AuthMiddleware identifies the user behind every request through the "auth"
// cookie and stores the result in the gin context for [UserID] to read.
//
// The cookie carries a JWT signed with secret (HS256) whose subject is the user
// identifier; it is issued for the path "/", lives 30 days and is HttpOnly.
// There are three cases:
//
//   - no cookie at all — a new user identifier is generated, the cookie is set
//     and the request counts as authenticated, so a first-time client can use
//     every endpoint right away;
//   - an authentic cookie — the user identifier is taken from its subject and
//     the request counts as authenticated;
//   - a cookie that is expired, malformed or signed with another secret — a
//     replacement cookie is issued, but the request counts as NOT
//     authenticated, so handler.URLHandler.UserURLs and
//     handler.URLHandler.DeleteUserURLs answer 401.
//
// The request is aborted with 500 if the identifier cannot be issued.
func AuthMiddleware(secret string) gin.HandlerFunc {
	key := []byte(secret)

	return func(c *gin.Context) {
		userID, authenticated, err := resolveUser(c, key)
		if err != nil {
			log.Error().Err(err).Msg("auth: failed to issue the user id")
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}

		c.Set(keyUserID, userID)
		c.Set(keyAuthenticated, authenticated)

		c.Next()
	}
}

// UserID returns the user identifier [AuthMiddleware] resolved for the request
// and whether that identifier is authentic. A false second return value means
// the request presented a cookie that failed verification; handlers that work
// with the links of a user must answer 401 in that case.
func UserID(c *gin.Context) (string, bool) {
	userID := c.GetString(keyUserID)

	return userID, userID != "" && c.GetBool(keyAuthenticated)
}

func resolveUser(c *gin.Context, key []byte) (string, bool, error) {
	cookie, err := c.Request.Cookie(authCookieName)
	if err == nil {
		userID, parseErr := auth.ParseToken(cookie.Value, key)
		if parseErr == nil {
			return userID, true, nil
		}
		if !errors.Is(parseErr, auth.ErrInvalidToken) {
			return "", false, parseErr
		}

		log.Warn().Msg("auth: rejected a cookie that is not authentic")

		userID, err := issue(c, key)
		if err != nil {
			return "", false, err
		}

		return userID, false, nil
	}

	userID, err := issue(c, key)
	if err != nil {
		return "", false, err
	}

	return userID, true, nil
}

func issue(c *gin.Context, key []byte) (string, error) {
	userID, err := auth.NewUserID()
	if err != nil {
		return "", err
	}

	token, err := auth.NewToken(userID, key, authCookieTTL)
	if err != nil {
		return "", err
	}

	http.SetCookie(c.Writer, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(authCookieTTL.Seconds()),
		HttpOnly: true,
	})

	return userID, nil
}
