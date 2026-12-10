package utils

import (
	"sync"
)

const chunkSize32KB = 32 * 1024

var pool32KB = sync.Pool{
	New: func() interface{} {
		b := make([]byte, chunkSize32KB)
		return &b
	},
}

// GetChunkBuffer32KB 从池中获取 32KB 切片用于流式搬运
func GetChunkBuffer32KB() []byte {
	ptr := pool32KB.Get().(*[]byte)
	return (*ptr)[:chunkSize32KB]
}

// PutChunkBuffer32KB 将 32KB 切片归还到池中
func PutChunkBuffer32KB(buf []byte) {
	if cap(buf) < chunkSize32KB {
		return
	}
	slice := buf[:chunkSize32KB]
	pool32KB.Put(&slice)
}
