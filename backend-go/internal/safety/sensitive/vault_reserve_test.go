package sensitive

import "testing"

func BenchmarkReserveRepeatedPlaceholder(b *testing.B) {
	const text = "MASKED_CUSTOM_ABCDEFGHIJKLM_END"
	body := []byte(text)
	v := NewVault()
	v.ReserveText(text)
	if _, ok := v.reserved[text]; !ok {
		b.Fatal("占位符未登记")
	}
	b.ReportAllocs()
	for b.Loop() {
		v.ReserveText(text)
		v.ReserveBytes(body)
	}
}
