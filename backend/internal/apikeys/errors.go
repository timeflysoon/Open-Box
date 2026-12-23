package apikeys

import "fmt"

// Error 是 API Key 管理接口的业务错误。
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func invalidRequest(msg string) error {
	return &Error{Status: 400, Code: "INVALID_REQUEST", Message: msg}
}

func invalidPermissions(msg string) error {
	return &Error{Status: 400, Code: "INVALID_PERMISSIONS", Message: msg}
}

func notFound(msg string) error {
	return &Error{Status: 404, Code: "NOT_FOUND", Message: msg}
}

func conflict(code, msg string) error {
	return &Error{Status: 409, Code: code, Message: msg}
}

func internalError(err error) error {
	return &Error{Status: 500, Code: "INTERNAL_ERROR", Message: fmt.Sprintf("内部错误:%v", err)}
}
