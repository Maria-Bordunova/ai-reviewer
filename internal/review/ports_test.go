package review

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeverityOrderAndParse(t *testing.T) {
	assert.Less(t, SeverityInfo, SeverityWarning)
	assert.Less(t, SeverityWarning, SeverityError)

	for in, want := range map[string]Severity{"info": SeverityInfo, " Warning ": SeverityWarning, "ERROR": SeverityError} {
		got, err := ParseSeverity(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	_, err := ParseSeverity("critical")
	require.Error(t, err)
}

func TestSeverityTextRoundTrip(t *testing.T) {
	b, err := json.Marshal(struct{ S Severity }{SeverityError})
	require.NoError(t, err)
	assert.JSONEq(t, `{"S":"error"}`, string(b))

	var v struct{ S Severity }
	require.NoError(t, json.Unmarshal([]byte(`{"S":"info"}`), &v))
	assert.Equal(t, SeverityInfo, v.S)
	require.Error(t, json.Unmarshal([]byte(`{"S":"bad"}`), &v))

	_, err = Severity(0).MarshalText()
	require.Error(t, err)
	assert.False(t, Severity(0).Valid())
	assert.Equal(t, "severity(0)", Severity(0).String())
}
