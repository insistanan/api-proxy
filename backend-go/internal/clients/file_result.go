package clients

// ClientFileError 标记需要保留文件冲突及部分提交信息的失败。
type ClientFileError struct{ cause error }

func (e *ClientFileError) Error() string { return e.cause.Error() }
func (e *ClientFileError) Unwrap() error { return e.cause }

func clientFileError(err error) error { return &ClientFileError{cause: err} }
