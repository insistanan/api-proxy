export function downloadBlob(filename: string, blob: Blob): void {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.style.display = 'none'
  document.body.appendChild(link)
  try {
    link.click()
  } finally {
    link.remove()
    // 留出浏览器消费下载链接的时间，避免立即释放导致下载中断。
    window.setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
}
