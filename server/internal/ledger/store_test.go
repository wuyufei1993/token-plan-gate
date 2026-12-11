package ledger

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// partBytes 返回序列化后的大小，与 limitPart 内部的口径一致。
func partBytes(t *testing.T, part map[string]any) int {
	t.Helper()
	data, err := json.Marshal(part)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return len(data)
}

func contentType(value string) [][2]string {
	return [][2]string{{"Content-Type", value}}
}

// fillTo 生成不超过 n 字节、且不切断字符的重复文本。
func fillTo(unit string, n int) string {
	if n <= 0 {
		return ""
	}
	var builder strings.Builder
	for builder.Len() < n {
		builder.WriteString(unit)
	}
	out := builder.String()
	if len(out) > n {
		cut := n
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = out[:cut]
	}
	return out
}

// 正文恰好填满采集分片时，序列化会因换行转义而超过上限。
// 旧实现直接把正文置空，用户只能看到「未采集」。
func TestLimitPartKeepsPrefixWhenBodyFillsCapture(t *testing.T) {
	const limit = 128 * 1024
	body := strings.Repeat("line\n", (limit-64)/5)
	request := map[string]any{
		"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
		"headers": contentType("application/json"),
		"body":    body, "truncated": false,
	}
	limitPart(request, limit)

	if size := partBytes(t, request); size > limit {
		t.Fatalf("part exceeds limit: %d > %d", size, limit)
	}
	kept, ok := request["body"].(string)
	if !ok || kept == "" {
		t.Fatalf("body should keep a prefix, got %#v", request["body"])
	}
	if !strings.HasPrefix(body, kept) {
		t.Fatal("kept content must be a prefix of the original body")
	}
	if request["truncated"] != true {
		t.Fatal("truncated flag must be set when the body is cut")
	}
	if request["headers"] == nil {
		t.Fatal("headers should survive when only the body needed trimming")
	}
}

func TestLimitPartKeepsBodyWhenItFits(t *testing.T) {
	const limit = 128 * 1024
	body := strings.Repeat("a", 1024)
	request := map[string]any{
		"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
		"headers": contentType("application/json"),
		"body":    body, "truncated": false,
	}
	limitPart(request, limit)
	if request["body"] != body || request["truncated"] != false {
		t.Fatalf("small body must be untouched: truncated=%v", request["truncated"])
	}
}

// 流式响应曾因正文与 SSE 各自接近分片上限而丢掉整个正文。
func TestLimitPartSharesStreamingResponse(t *testing.T) {
	const limit = 128 * 1024
	body := strings.Repeat("x", 64*1024)
	sseText := strings.Repeat("data: {\"delta\":\"y\"}\n\n", 4000)
	response := map[string]any{
		"protocol": "HTTP/1.1", "http_status": 200,
		"headers":       contentType("text/event-stream; charset=utf-8"),
		"body":          body,
		"truncated":     false,
		"sse":           sseText,
		"sse_truncated": false,
	}
	limitPart(response, limit)

	if size := partBytes(t, response); size > limit {
		t.Fatalf("response exceeds limit: %d > %d", size, limit)
	}
	keptBody, _ := response["body"].(string)
	keptSSE, _ := response["sse"].(string)
	if keptBody == "" || keptSSE == "" {
		t.Fatalf("both body and sse should keep a prefix, body=%d sse=%d", len(keptBody), len(keptSSE))
	}
	if !strings.HasPrefix(body, keptBody) || !strings.HasPrefix(sseText, keptSSE) {
		t.Fatal("kept content must be prefixes of the originals")
	}
	// 正文只有 64 KiB，在 128 KiB 限额下应能完整保留；SSE 必须被裁并标记。
	if len(keptBody) != len(body) || response["truncated"] != false {
		t.Fatalf("短正文应完整保留: kept=%d/%d truncated=%v",
			len(keptBody), len(body), response["truncated"])
	}
	if response["sse_truncated"] != true {
		t.Fatalf("SSE 被裁剪后必须标记: %v", response["sse_truncated"])
	}
}

// 多字节字符不能被切成半个 rune，否则存进去就是非法 UTF-8。
func TestLimitPartKeepsValidUTF8(t *testing.T) {
	const limit = 4096
	body := strings.Repeat("中文内容", 4000)
	request := map[string]any{
		"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
		"headers": contentType("application/json"),
		"body":    body, "truncated": false,
	}
	limitPart(request, limit)
	kept, _ := request["body"].(string)
	if kept == "" {
		t.Fatal("expected a prefix")
	}
	if !utf8.ValidString(kept) {
		t.Fatal("kept content must be valid UTF-8")
	}
	if !strings.HasPrefix(body, kept) {
		t.Fatal("kept content must be a prefix")
	}
}

// 固定开销本身超过限额时（例如超长响应头），仍要保证落库结果不超过限额。
func TestLimitPartDropsContentWhenOverheadExceedsLimit(t *testing.T) {
	request := map[string]any{
		"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
		"headers": [][2]string{{"X-Huge", strings.Repeat("h", 8192)}},
		"body":    strings.Repeat("b", 8192), "truncated": false,
	}
	limitPart(request, 1024)
	if request["body"] != nil || request["truncated"] != true {
		t.Fatalf("body should be dropped with a flag: %#v", request["body"])
	}
}

// 采集层已按原始字节截断，落库层即使能完整放下这份内容，也不能把标记改成「完整」。
// 输入必须真正超限，否则会走快速返回，无法验证裁剪路径上的标记处理。
func TestLimitPartPreservesUpstreamTruncationFlag(t *testing.T) {
	const limit = 64 * 1024
	body := strings.Repeat("a", 1000)
	sseText := strings.Repeat("data: chunk\n\n", 30000)
	response := map[string]any{
		"protocol": "HTTP/1.1", "http_status": 200,
		"headers": contentType("text/event-stream"),
		"body":    body, "truncated": true,
		"sse": sseText, "sse_truncated": false,
	}
	limitPart(response, limit)
	if response["body"] != body {
		t.Fatal("正文应完整保留")
	}
	if response["truncated"] != true {
		t.Fatal("采集层的截断标记被清除了，用户会误以为正文完整")
	}
	if response["sse_truncated"] != true {
		t.Fatal("SSE 本次被裁剪，应标记")
	}
}

// 采集层标记了 SSETruncated、但本次能完整放下时，仍要保留标记。
// 输入必须真正超限，否则会走快速返回，无法验证裁剪路径上的标记处理。
func TestLimitPartPreservesUpstreamSSETruncationFlag(t *testing.T) {
	const limit = 4096
	sseText := "data: ok\n\n"
	response := map[string]any{
		"protocol": "HTTP/1.1", "http_status": 200,
		"headers": contentType("text/event-stream"),
		"body":    strings.Repeat("b", 8000), "truncated": false,
		"sse": sseText, "sse_truncated": true,
	}
	if partBytes(t, response) <= limit {
		t.Fatal("测试输入必须先超限，否则走快速返回等于空跑")
	}
	limitPart(response, limit)
	if response["sse_truncated"] != true {
		t.Fatalf("采集层的 SSE 截断标记被清除了: %v", response["sse_truncated"])
	}
	if response["sse"] != sseText {
		t.Fatal("SSE 内容完整，应原样保留")
	}
}

// 缺失 sse 键时，连 sse 字段本身都不应被创建。
func TestLimitPartDoesNotCreateSSEFieldWhenAbsent(t *testing.T) {
	request := map[string]any{
		"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
		"headers": contentType("application/json"),
		"body":    strings.Repeat("c", 80000), "truncated": false,
	}
	limitPart(request, 32*1024)
	if _, exists := request["sse"]; exists {
		t.Fatalf("没有 sse 键时不应写入该字段: %v", request["sse"])
	}
	if _, exists := request["sse_truncated"]; exists {
		t.Fatalf("没有 sse 键时不应创建 sse_truncated: %v", request["sse_truncated"])
	}
}

// 非流式响应带空 sse 时，不能在裁剪路径上被标成已截断。
func TestLimitPartDoesNotMarkEmptySSEAsTruncated(t *testing.T) {
	request := map[string]any{
		"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
		"headers": contentType("application/json"),
		"body":    strings.Repeat("<a>&", 40000), "truncated": false,
		"sse": "", "sse_truncated": false,
	}
	limitPart(request, 64*1024)
	if request["sse_truncated"] != false {
		t.Fatalf("没有 SSE 内容时不应标记截断: %v", request["sse_truncated"])
	}
	if request["body"] == nil {
		t.Fatal("正文应保留前缀")
	}
}

// 正文完整、仅 SSE 超限时，不能因为整体超限就给正文也打上截断标记。
func TestLimitPartDoesNotMarkCompleteBodyAsTruncated(t *testing.T) {
	const limit = 512 * 1024
	body := strings.Repeat(`{"id":"resp_x","status":"completed"}`, 30)
	sseText := strings.Repeat(`data: {"delta":"quoted \" text"}`+"\n\n", 20000)
	response := map[string]any{
		"protocol": "HTTP/1.1", "http_status": 200,
		"headers": contentType("text/event-stream"),
		"body":    body, "truncated": false,
		"sse": sseText, "sse_truncated": false,
	}
	limitPart(response, limit)

	if response["body"] != body {
		t.Fatal("正文应完整保留")
	}
	if response["truncated"] != false {
		t.Fatal("正文完整时不应标记 truncated，否则前端会显示矛盾的「正文已截断」")
	}
	if response["sse_truncated"] != true {
		t.Fatal("SSE 被裁剪后必须标记")
	}
}

// 空 SSE 字符串不应被当作「被裁空」而标记。
func TestLimitPartLeavesEmptySSEUnmarked(t *testing.T) {
	response := map[string]any{
		"protocol": "HTTP/1.1", "http_status": 200,
		"headers": contentType("text/event-stream"),
		"body":    strings.Repeat("b", 40000), "truncated": false,
		"sse": "", "sse_truncated": false,
	}
	limitPart(response, 64*1024)
	if response["sse_truncated"] != false {
		t.Fatalf("空 SSE 不应被标记截断: %v", response["sse_truncated"])
	}
}

// 正文完整但额度被 SSE 占满时，仍要正确标记 body 为完整。
func TestLimitPartBodyFlagDowngradeNeedsHeadroom(t *testing.T) {
	const limit = 4096
	body := strings.Repeat("a", 64)
	for pad := 0; pad < 8; pad++ {
		response := map[string]any{
			"protocol": "HTTP/1.1", "http_status": 200,
			"headers": contentType("text/event-stream"),
			"body":    body, "truncated": false,
			"sse": strings.Repeat("s", 8192+pad), "sse_truncated": false,
		}
		limitPart(response, limit)
		if size := partBytes(t, response); size > limit {
			t.Fatalf("pad=%d: 超限 %d > %d", pad, size, limit)
		}
		if response["body"] != body {
			t.Fatalf("pad=%d: 正文应完整保留", pad)
		}
		if response["truncated"] != false {
			t.Fatalf("pad=%d: 正文完整却被标记截断", pad)
		}
	}
}

// 标记的字节开销会随真值变化（"false" 比 "true" 多 1 字节）。
// 必须在每个 limit 的边界上逐字节扫描，确保标记与实际完整性一致。
func TestLimitPartFlagsHonestAcrossByteBoundaries(t *testing.T) {
	body := strings.Repeat("a", 64)
	for _, limit := range []int{512, 1024, 4096} {
		for sseLen := 0; sseLen < limit+64; sseLen++ {
			response := map[string]any{
				"protocol": "HTTP/1.1", "http_status": 200,
				"headers": contentType("text/event-stream"),
				"body":    body, "truncated": false,
				"sse": strings.Repeat("s", sseLen), "sse_truncated": false,
			}
			limitPart(response, limit)
			if size := partBytes(t, response); size > limit {
				t.Fatalf("limit=%d sseLen=%d: 超限 %d", limit, sseLen, size)
			}
			keptBody, _ := response["body"].(string)
			keptSSE, _ := response["sse"].(string)
			bodyComplete := keptBody == body
			sseComplete := keptSSE == strings.Repeat("s", sseLen)
			if bodyComplete && response["truncated"] == true {
				t.Fatalf("limit=%d sseLen=%d: 正文完整却被标记截断", limit, sseLen)
			}
			if !bodyComplete && response["truncated"] != true {
				t.Fatalf("limit=%d sseLen=%d: 正文被裁却未标记", limit, sseLen)
			}
			if sseComplete && response["sse_truncated"] == true {
				t.Fatalf("limit=%d sseLen=%d: SSE 完整却被标记截断", limit, sseLen)
			}
			if !sseComplete && response["sse_truncated"] != true {
				t.Fatalf("limit=%d sseLen=%d: SSE 被裁却未标记", limit, sseLen)
			}
		}
	}
}

// fitPrefix 在极小预算下也必须单调、合法、不超限。
func TestFitPrefixMonotonicAndBounded(t *testing.T) {
	for _, text := range []string{
		"中a", "😀a", "a😀b", strings.Repeat("中😀", 20), strings.Repeat("<x>&", 30),
	} {
		prev := 0
		for ceiling := 0; ceiling <= 200; ceiling++ {
			part := map[string]any{"body": "", "truncated": false}
			kept := fitPrefix(part, "body", text, ceiling)
			if kept != "" {
				if !utf8.ValidString(kept) || !strings.HasPrefix(text, kept) {
					t.Fatalf("text=%q ceiling=%d: 前缀非法 %q", text, ceiling, kept)
				}
				if size := partBytes(t, part); size > ceiling {
					t.Fatalf("text=%q ceiling=%d: 超限 %d", text, ceiling, size)
				}
			}
			if len(kept) < prev {
				t.Fatalf("text=%q ceiling=%d: 长度倒退 %d < %d", text, ceiling, len(kept), prev)
			}
			prev = len(kept)
		}
	}
}

// 额度极小时也必须返回合法 UTF-8，不能切出半个字符。
func TestFitPrefixNeverSplitsRunes(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
	}{
		{"中文", strings.Repeat("中", 50)},
		{"emoji", strings.Repeat("😀", 50)},
		{"混合", strings.Repeat("a中😀b", 40)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for extra := 0; extra <= 40; extra++ {
				part := map[string]any{"body": "", "truncated": false}
				kept := fitPrefix(part, "body", tc.text, extra)
				if kept == "" {
					continue
				}
				if !utf8.ValidString(kept) {
					t.Fatalf("extra=%d: 返回了非法 UTF-8 前缀 %q", extra, kept)
				}
				if !strings.HasPrefix(tc.text, kept) {
					t.Fatalf("extra=%d: 不是原文前缀", extra)
				}
			}
		})
	}
}

// 未超限时必须原样返回，不触碰任何字段或标记。
func TestLimitPartLeavesWithinLimitUntouched(t *testing.T) {
	part := map[string]any{
		"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
		"headers": contentType("application/json"),
		"body":    "small", "truncated": false,
	}
	before := partBytes(t, part)
	limitPart(part, 1024*1024)
	if partBytes(t, part) != before || part["body"] != "small" || part["truncated"] != false {
		t.Fatal("未超限时不应改动内容")
	}
	limitPart(part, 0)
	if part["body"] != "small" {
		t.Fatal("limit<=0 时不应改动内容")
	}
}

// 覆盖 limitPart 的核心不变量，用组合替代逐个手写用例。
func TestLimitPartInvariants(t *testing.T) {
	type shape struct {
		name     string
		body     any
		sse      any
		hasSSE   bool
		upstream bool
	}
	shapes := []shape{
		{"纯正文", strings.Repeat("a", 5000), nil, false, false},
		{"含换行正文", strings.Repeat("line\n", 2000), nil, false, false},
		{"含HTML转义字符", strings.Repeat("<T>&", 3000), nil, false, false},
		{"多字节正文", strings.Repeat("中😀", 2000), nil, false, false},
		{"空正文", "", nil, false, false},
		{"结构化正文", map[string]any{"id": "x"}, nil, false, false},
		{"正文加流式", strings.Repeat("b", 3000), strings.Repeat("data: x\n\n", 5000), true, false},
		{"正文加空流式", strings.Repeat("c", 3000), "", true, false},
		{"正文加结构化流式", strings.Repeat("d", 3000), map[string]any{"text": "y"}, true, false},
		{"短正文加长流式", strings.Repeat("e", 80), strings.Repeat("data: y\n\n", 9000), true, false},
		{"采集层已截断", strings.Repeat("f", 2000), strings.Repeat("data: z\n\n", 9000), true, true},
	}

	for _, limit := range []int{256, 1024, 4096, 32 * 1024} {
		for _, shape := range shapes {
			t.Run(shape.name, func(t *testing.T) {
				part := map[string]any{
					"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
					"headers": contentType("application/json"),
					"body":    shape.body, "truncated": shape.upstream,
				}
				if shape.hasSSE {
					part["sse"] = shape.sse
					part["sse_truncated"] = false
				}
				origBodyText, origBodyIsText := shape.body.(string)
				origSSEText, origSSEIsText := shape.sse.(string)

				limitPart(part, limit)

				if size := partBytes(t, part); size > limit {
					// 元数据本身超限的极端情形，此处输入很小，不应发生。
					t.Fatalf("limit=%d: 超限 %d", limit, size)
				}
				if kept, ok := part["body"].(string); ok && origBodyIsText {
					if !strings.HasPrefix(origBodyText, kept) || !utf8.ValidString(kept) {
						t.Fatal("正文不是合法原文前缀")
					}
				}
				if kept, ok := part["sse"].(string); ok && origSSEIsText {
					if !strings.HasPrefix(origSSEText, kept) || !utf8.ValidString(kept) {
						t.Fatal("SSE 不是合法原文前缀")
					}
				}
				bodyKept, _ := part["body"].(string)
				bodyComplete := origBodyIsText && bodyKept == origBodyText
				if bodyComplete && !shape.upstream && part["truncated"] == true {
					t.Fatal("正文完整却被标记为截断")
				}
				if origBodyIsText && !bodyComplete && part["truncated"] != true {
					t.Fatal("正文被裁剪却未标记")
				}
				if _, exists := part["sse_truncated"]; exists && !shape.hasSSE {
					t.Fatal("没有 sse 却创建了 sse_truncated")
				}
				if _, exists := part["sse"]; exists && !shape.hasSSE {
					t.Fatal("没有 sse 却创建了 sse 字段")
				}
			})
		}
	}
}

// 落库结果必须始终不超过限额（元数据本身超限的极端情形除外）。
func TestLimitPartRespectsLimitAcrossSizes(t *testing.T) {
	texts := []string{
		strings.Repeat("a", 5000),
		strings.Repeat("line\n", 2000),
		strings.Repeat("<T>&", 3000),
		strings.Repeat("中😀", 2000),
	}
	for _, limit := range []int{1024, 4096, 16 * 1024, 64 * 1024} {
		for index, text := range texts {
			request := map[string]any{
				"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
				"headers":   contentType("application/json"),
				"body":      text,
				"truncated": false,
			}
			response := map[string]any{
				"protocol": "HTTP/1.1", "http_status": 200,
				"headers":   contentType("text/event-stream"),
				"body":      map[string]any{"id": "resp_x"},
				"truncated": false, "sse": text, "sse_truncated": false,
			}
			limitPart(request, limit)
			limitPart(response, limit)
			if size := partBytes(t, request); size > limit {
				t.Fatalf("limit=%d text=%d: 请求 %d 字节超限", limit, index, size)
			}
			if size := partBytes(t, response); size > limit {
				t.Fatalf("limit=%d text=%d: 响应 %d 字节超限", limit, index, size)
			}
		}
	}
}

// 结构化 sse 无法按前缀裁剪，超出限额时应整体丢弃并标记，而不是超限落库。
func TestLimitPartDropsOversizedStructuredSSE(t *testing.T) {
	response := map[string]any{
		"protocol": "HTTP/1.1", "http_status": 200,
		"headers": contentType("text/event-stream"), "body": "",
		"truncated":     false,
		"sse":           map[string]any{"text": strings.Repeat("z", 8192)},
		"sse_truncated": false,
	}
	limitPart(response, 4096)
	if response["sse"] != nil || response["sse_truncated"] != true {
		t.Fatalf("结构化 SSE 超限时应丢弃并标记: sse=%v flag=%v",
			response["sse"], response["sse_truncated"])
	}
	if size := partBytes(t, response); size > 4096 {
		t.Fatalf("仍未收敛到限额内: %d", size)
	}
}

// 各种文本形态下逐字节扫描：标记必须与内容完整性一致。
func TestLimitPartHonestFlagsSweep(t *testing.T) {
	texts := []string{
		strings.Repeat("a", 3),
		strings.Repeat("中", 3),
		strings.Repeat("😀", 3),
		"a中😀b中😀",
		strings.Repeat("line\n", 3),
		strings.Repeat("<a>&", 3),
	}
	for _, limit := range []int{256, 512, 1024} {
		for _, text := range texts {
			for n := 0; n <= limit+32; n++ {
				body := fillTo(text, n)
				part := map[string]any{
					"method": "POST", "path": "/v1/responses", "protocol": "HTTP/1.1",
					"headers": contentType("application/json"),
					"body":    body, "truncated": false,
				}
				limitPart(part, limit)
				kept, _ := part["body"].(string)
				if !strings.HasPrefix(body, kept) || !utf8.ValidString(kept) {
					t.Fatalf("limit=%d n=%d: 前缀非法", limit, n)
				}
				if size := partBytes(t, part); size > limit {
					// 元数据本身超限：此时正文必被丢弃且已标记。
					if part["truncated"] != true {
						t.Fatalf("limit=%d n=%d: 超限却未标记", limit, n)
					}
					continue
				}
				complete := kept == body
				if complete && part["truncated"] == true {
					t.Fatalf("limit=%d n=%d: 正文完整却标截断", limit, n)
				}
				if !complete && part["truncated"] != true {
					t.Fatalf("limit=%d n=%d: 正文被裁却未标记", limit, n)
				}
			}
		}
	}
}
