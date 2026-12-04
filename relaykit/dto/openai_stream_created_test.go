package dto

import (
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 个别上游流式 created 回小数，原来按 int64 解析整条流 500。
func TestChatCompletionsStreamResponseCreatedTolerant(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{`{"id":"x","created":1795924095.184,"model":"m"}`, 1795924095},
		{`{"id":"x","created":1795924095,"model":"m"}`, 1795924095},
		{`{"id":"x","created":"1795924095","model":"m"}`, 1795924095},
		{`{"id":"x","created":null,"model":"m"}`, 0},
		{`{"id":"x","model":"m"}`, 0},
	}
	for _, tc := range cases {
		var r ChatCompletionsStreamResponse
		require.NoError(t, kitutil.Unmarshal([]byte(tc.in), &r), tc.in)
		assert.Equal(t, tc.want, r.Created, tc.in)
		assert.Equal(t, "x", r.Id, tc.in)
		assert.Equal(t, "m", r.Model, tc.in)
	}

	var r ChatCompletionsStreamResponse
	require.NoError(t, kitutil.Unmarshal([]byte(`{"created":1.5,"choices":[{"index":0,"delta":{"content":"hi"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`), &r))
	require.Len(t, r.Choices, 1)
	require.NotNil(t, r.Usage)
	assert.Equal(t, 3, r.Usage.PromptTokens)
	assert.Equal(t, 2, r.Usage.CompletionTokens)

	out, err := kitutil.Marshal(r)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"created":1,`)
}
