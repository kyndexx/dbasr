//go:build windows

package tray

import (
	"fmt"
	"strings"
	"testing"
)

func testMaskEqual(a, b *textMask) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.w != b.w || a.h != b.h || len(a.a) != len(b.a) {
		return false
	}
	for i := range a.a {
		if a.a[i] != b.a[i] {
			return false
		}
	}
	return true
}

func TestGetSmallMaskCacheHitSkipsFitAndUsesRawKey(t *testing.T) {
	a := NewApp()
	raw := strings.Repeat("很长的截断测试文本", 12)
	sentinel := &cachedMask{}
	key := smallMaskKey{kind: 3, maxW: 80, text: raw}
	a.smallMasks = map[smallMaskKey]*cachedMask{key: sentinel}

	if got := a.getSmallMask(3, 1, raw, false, 80); got != sentinel {
		t.Fatal("cache hit by raw text/maxW/kind did not return cached mask")
	}
	if len(a.smallMasks) != 1 {
		t.Fatalf("cache hit mutated map: len=%d", len(a.smallMasks))
	}
}

func TestGetSmallMaskCacheKeysCapAndFittedOutput(t *testing.T) {
	font := createUIFont(-17, 500, GB2312_CHARSET, utf16Ptr("Microsoft YaHei UI"))
	if font == 0 {
		t.Skip("GDI font creation unavailable in this environment")
	}
	defer procDeleteObject.Call(font)

	a := NewApp()
	longText := strings.Repeat("这是一个用于验证截断与缓存的较长文本", 6)
	const maxW int32 = 80
	first := a.getSmallMask(3, font, longText, true, maxW)
	if first == nil || first.mask == nil {
		t.Skip("GDI/GDI+ text mask rendering unavailable in this environment")
	}
	if first.shadow == nil {
		t.Fatal("shadow mask missing when shadow=true")
	}
	fitted := a.fitSingleLine(font, longText, maxW)
	if fitted == longText || !strings.HasSuffix(fitted, "…") {
		t.Fatalf("test setup expected truncation: fitted=%q", fitted)
	}

	// 缓存中渲染的必须是与 fitSingleLine 相同的截断文本。
	expected := (&App{dpi: 96}).getSmallMask(3, font, fitted, true, 0)
	if expected == nil || expected.mask == nil {
		t.Fatal("expected mask render returned nil")
	}
	if !testMaskEqual(first.mask, expected.mask) || !testMaskEqual(first.shadow, expected.shadow) {
		t.Fatal("cached mask does not match direct render of fitted text")
	}

	// 相同参数再次调用命中同一缓存对象，不重新渲染。
	if second := a.getSmallMask(3, font, longText, true, maxW); second != first {
		t.Fatal("second identical getSmallMask call did not hit cache")
	}
	if len(a.smallMasks) != 1 {
		t.Fatalf("cache size after hit = %d, want 1", len(a.smallMasks))
	}
	rawKey := smallMaskKey{kind: 3, maxW: maxW, text: longText}
	if _, ok := a.smallMasks[rawKey]; !ok {
		t.Fatal("cache key does not use raw text")
	}

	// 不同 maxW 与 kind 必须区分缓存条目。
	otherMax := a.getSmallMask(3, font, longText, false, maxW+20)
	if otherMax == first {
		t.Fatal("different maxW hit same cache entry")
	}
	otherKind := a.getSmallMask(4, font, longText, false, maxW)
	if otherKind == first || otherKind == otherMax {
		t.Fatal("different kind hit same cache entry")
	}
	if len(a.smallMasks) != 3 {
		t.Fatalf("cache size after distinct keys = %d, want 3", len(a.smallMasks))
	}

	// 字体/DPI 变化通过 clearOverlayCaches 清空缓存。
	a.clearOverlayCaches()
	if a.smallMasks != nil {
		t.Fatal("clearOverlayCaches did not reset smallMasks")
	}
	recreated := a.getSmallMask(3, font, longText, true, maxW)
	if recreated == first || recreated == nil {
		t.Fatal("cache was not repopulated with a fresh mask after clear")
	}

	// 达到 96 条上限后插入新条目应重置缓存，只保留本次新条目。
	a.smallMasks = make(map[smallMaskKey]*cachedMask, 96)
	for i := 0; i < 96; i++ {
		a.smallMasks[smallMaskKey{kind: 90, maxW: int32(i), text: fmt.Sprintf("dummy-%d", i)}] = &cachedMask{}
	}
	capped := a.getSmallMask(5, font, "cap", false, 0)
	if capped == nil {
		t.Fatal("getSmallMask after cap reset returned nil")
	}
	if len(a.smallMasks) != 1 {
		t.Fatalf("cache size after cap reset = %d, want 1", len(a.smallMasks))
	}
	if _, ok := a.smallMasks[smallMaskKey{kind: 5, text: "cap"}]; !ok {
		t.Fatal("new entry missing after cache cap reset")
	}
}
