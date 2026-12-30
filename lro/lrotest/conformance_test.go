package lrotest_test

import (
	"testing"

	"github.com/AndreiCocan/aip/lro"
	"github.com/AndreiCocan/aip/lro/lrotest"
)

func TestMemoryStoreConformance(t *testing.T) {
	lrotest.RunStoreConformance(t, func(*testing.T) lro.Store {
		return lro.NewMemoryStore()
	})
}
