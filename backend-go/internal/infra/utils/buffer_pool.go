package utils

import (
	"sync"
)

const chunkSize32KB = 32 * 1024

var pool32KB = sync.Pool{
	New: func() interface{} {
		return new([chunkSize32KB]byte)
	},
}

// GetChunkBufferPtr32KB 从池中获取指向固定 32KB 数组的指针，归还时不产生 slice header 堆逃逸。
func GetChunkBufferPtr32KB() *[chunkSize32KB]byte {
	return pool32KB.Get().(*[chunkSize32KB]byte)
}

// PutChunkBufferPtr32KB 将 32KB 数组指针归还到池中。
func PutChunkBufferPtr32KB(ptr *[chunkSize32KB]byte) {
	if ptr == nil {
		return
	}
	pool32KB.Put(ptr)
}
