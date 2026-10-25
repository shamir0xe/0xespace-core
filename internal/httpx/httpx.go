// Package httpx holds the JSON error format and request helpers shared by handlers.
package httpx

import (
	"errors"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
)

func init() {
	// Report JSON field names (not Go field names) in validation errors.
	if v, ok := binding.Validator.Engine().(*validator.Validate); ok {
		v.RegisterTagNameFunc(func(f reflect.StructField) string {
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "-" {
				return ""
			}
			return name
		})
	}
}

// Error is an API error rendered as {"error": {"code": ..., "message": ...}}.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func NewError(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

var (
	ErrInvalidRequest = NewError(http.StatusBadRequest, "invalid_request", "the request body is invalid")
	ErrUnauthorized   = NewError(http.StatusUnauthorized, "unauthorized", "authentication required")
	ErrForbidden      = NewError(http.StatusForbidden, "forbidden", "you are not allowed to do this")
	ErrNotFound       = NewError(http.StatusNotFound, "not_found", "resource not found")
	ErrRateLimited    = NewError(http.StatusTooManyRequests, "rate_limited", "too many requests, slow down")
	ErrInternal       = NewError(http.StatusInternalServerError, "internal_error", "internal server error")
)

type errorBody struct {
	Error *Error `json:"error"`
}

// Abort writes err as a JSON error response. Errors that are not *Error are
// recorded on the context (and logged by the logger middleware) and reported as 500.
func Abort(c *gin.Context, err error) {
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		_ = c.Error(err)
		apiErr = ErrInternal
	}
	c.AbortWithStatusJSON(apiErr.Status, errorBody{Error: apiErr})
}

// BindJSON decodes the body into dst and writes a 400 on failure.
func BindJSON(c *gin.Context, dst any) bool {
	err := c.ShouldBindJSON(dst)
	if err == nil {
		return true
	}
	msg := ErrInvalidRequest.Message
	var verrs validator.ValidationErrors
	if errors.As(err, &verrs) {
		parts := make([]string, 0, len(verrs))
		for _, fe := range verrs {
			if fe.Tag() == "required" {
				parts = append(parts, fe.Field()+" is required")
			} else {
				parts = append(parts, fe.Field()+" is invalid")
			}
		}
		msg = strings.Join(parts, "; ")
	}
	Abort(c, NewError(http.StatusBadRequest, ErrInvalidRequest.Code, msg))
	return false
}
