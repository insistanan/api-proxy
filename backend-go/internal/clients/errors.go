package clients

import "errors"

var errClientEdit = errors.New("客户端配置修改无效")

// ClientInputError 表示调用参数无效，保留原文和底层错误链。
type ClientInputError struct{ cause error }

func (e *ClientInputError) Error() string { return e.cause.Error() }
func (e *ClientInputError) Unwrap() error { return e.cause }

func invalidClientInput(err error) error { return &ClientInputError{cause: err} }

// ClientRevisionError 表示编辑前的读取修订前置条件未满足。
type ClientRevisionError struct{ cause error }

func (e *ClientRevisionError) Error() string { return e.cause.Error() }
func (e *ClientRevisionError) Unwrap() error { return e.cause }

// IsClientEditError 区分已有编辑器返回的输入错误与文件提交失败。
func IsClientEditError(err error) bool { return errors.Is(err, errClientEdit) }

// ClientOperationError 表示操作的失败类别，HTTP 映射由接入层决定。
type ClientOperationError struct {
	Kind    string
	Message string
	Code    string
}

func (e *ClientOperationError) Error() string { return e.Message }

func operationFailure(kind, message, code string) error {
	return &ClientOperationError{Kind: kind, Message: message, Code: code}
}

// ClientFileError 标记需要保留文件冲突及部分提交信息的失败。
type ClientFileError struct{ cause error }

func (e *ClientFileError) Error() string { return e.cause.Error() }
func (e *ClientFileError) Unwrap() error { return e.cause }

func clientFileError(err error) error { return &ClientFileError{cause: err} }
