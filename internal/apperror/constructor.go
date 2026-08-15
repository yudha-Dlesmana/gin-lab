package apperror

func New(code Code, msg string) *Error {
	return &Error{
		Code:    code,
		Message: msg,
	}
}

func Wrap(code Code, msg string, cause error) *Error {
	return &Error{
		Code:    code,
		Message: msg,
		cause:   cause,
	}
}

func NotFound(msg string) *Error {
	return New(CodeNotFound, msg)
}

func Conflict(msg string) *Error {
	return New(CodeConflict, msg)
}

func Unauthorized(msg string) *Error {
	return New(CodeUnauthorized, msg)
}

func Forbidden(msg string) *Error {
	return New(CodeForbidden, msg)
}

func RateLimited(msg string) *Error {
	return New(CodeRateLimited, msg)
}

func Validation(msg string) *Error {
	return New(CodeValidation, msg)
}

func ValidationFields(msg string, fields []FieldError) *Error {
	return New(CodeValidation, msg).WithDetails(fields)
}

func Internal(cause error) *Error {
	return Wrap(CodeInternal, "internal server error", cause)
}

func Unavailable(msg string, cause error) *Error {
	return Wrap(CodeUnavailable, msg, cause)
}

func DeadlineExceeded(msg string, cause error) *Error {
	return Wrap(CodeDeadlineExceeded, msg, cause)
}

func PayloadTooLarge(msg string, cause error) *Error {
	return Wrap(CodePayloadTooLarge, msg, cause)
}

func Canceled(msg string, cause error) *Error {
	return Wrap(CodeCanceled, msg, cause)
}
