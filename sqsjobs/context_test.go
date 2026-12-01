package sqsjobs

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/roadrunner-server/api-plugins/v6/jobs"
	"github.com/stretchr/testify/require"
)

func TestItemContextJSON(t *testing.T) {
	tests := []struct {
		name        string
		job         string
		headers     map[string][]string
		wantJob     string
		wantHeaders string
	}{
		{name: "nil headers", job: "Job", wantJob: "Job", wantHeaders: `{}`},
		{name: "nil header values", job: "Job", headers: map[string][]string{"values": nil}, wantJob: "Job", wantHeaders: `{"values":[]}`},
		{name: "invalid job text", job: "\xff", wantJob: "\ufffd", wantHeaders: `{}`},
		{name: "invalid header text", job: "Job", headers: map[string][]string{"values": {"\xff"}}, wantJob: "Job", wantHeaders: "{\"values\":[\"\ufffd\"]}"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			item := &Item{Job: tc.job, headers: tc.headers, Options: &Options{Pipeline: "test"}}
			data, err := item.Context()
			require.NoError(t, err)
			require.Contains(t, string(data), `"job":"`+tc.wantJob+`"`)
			require.Contains(t, string(data), `"headers":`+tc.wantHeaders)
		})
	}
}

func TestPackAndUnpackInvalidUTF8Headers(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "pack binary header",
			run: func(t *testing.T) {
				q := aws.String("sqs-test")
				item := &Item{
					Ident:   "job-id",
					Job:     "Job",
					Payload: []byte("{}"),
					headers: map[string][]string{"bin": {"\xff"}},
					Options: &Options{},
				}

				out, err := item.pack(q, q, "")
				require.NoError(t, err)
				require.Equal(t, []byte("{\"bin\":[\"\ufffd\"]}"), out.MessageAttributes[jobs.RRHeaders].BinaryValue)
			},
		},
		{
			name: "unpack RRHeaders binary value",
			run: func(t *testing.T) {
				item := newTestDriver().unpack(&types.Message{
					Body: aws.String("{}"),
					MessageAttributes: map[string]types.MessageAttributeValue{
						jobs.RRID:      strAttr("job-id"),
						jobs.RRHeaders: {DataType: aws.String(BinaryType), BinaryValue: []byte("{\"bin\":[\"\xff\"]}")},
					},
				})

				require.Equal(t, []string{"\ufffd"}, item.Headers()["bin"])
			},
		},
		{
			name: "unpack foreign binary attribute and marshal context",
			run: func(t *testing.T) {
				item := newTestDriver().unpack(&types.Message{
					Body: aws.String("{}"),
					MessageAttributes: map[string]types.MessageAttributeValue{
						"bin": {DataType: aws.String(BinaryType), BinaryValue: []byte{0xff}},
					},
				})

				data, err := item.Context()
				require.NoError(t, err)
				require.Contains(t, string(data), `"headers":`+"{\"bin\":[\"\ufffd\"]}")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, tc.run)
	}
}
