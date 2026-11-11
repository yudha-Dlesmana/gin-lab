package apperror

import "errors"

func From(err error) *Error {
	if appErr, ok := errors.AsType[*Error](err); ok {
		return appErr
	}
	return Internal(err)
}

func IsCode(err error, code Code) bool {
	appErr, ok := errors.AsType[*Error](err)
	return ok && appErr.Code == code
}
