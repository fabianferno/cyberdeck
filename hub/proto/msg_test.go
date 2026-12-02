package proto

import (
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

func sessionID() (id [16]byte) {
	copy(id[:], seq(0, 16))
	return id
}

// Expected encodings are written out by hand from docs/PROTOCOL.md §3.
var msgCases = []struct {
	name string
	typ  uint8
	msg  Payload
	hex  string
}{
	{"PING", 0x01, Ping{T: 0x01020304}, "04030201"},
	{"PONG", 0x02, Pong{T: 0x01020304}, "04030201"},
	{"ACK", 0x03, Ack{Seq: 0x1234}, "3412"},
	{"RESUME", 0x04, Resume{SessionID: sessionID()}, "000102030405060708090a0b0c0d0e0f"},
	{"SESSION", 0x05, Session{SessionID: sessionID(), Resumed: true}, "000102030405060708090a0b0c0d0e0f" + "01"},
	{"OPEN", 0x10, Open{Kind: KindTerm}, "01"},
	{"CLOSE", 0x11, Close{}, ""},
	{"SCREEN_FULL", 0x20, ScreenFull{Seq: 7, Cols: 2, Rows: 1, Cells: []Cell{{'A', 0x14}, {'B', 0x81}}},
		"0700" + "02" + "01" + "4114" + "4281"},
	{"SCREEN_DIFF", 0x21, ScreenDiff{Seq: 8, BaseSeq: 7, Runs: mustHex("0205024114428103008520" + "07ff")},
		"0800" + "0700" + "0205024114428103008520" + "07ff"},
	{"CURSOR", 0x22, Cursor{Col: 3, Row: 4, Visible: true}, "030401"},
	{"INPUT_LINE", 0x30, InputLine{Text: "ls -la"}, "06" + "6c73202d6c61"},
	{"INPUT_KEY", 0x31, InputKey{Key: 0x1b, Mods: 0x01}, "1b01"},
	{"MACROS", 0x32, Macros{Macros: []Macro{{Label: "df", Text: "df -h"}, {Label: "up", Text: ""}}},
		"02" + "026466" + "056466202d68" + "027570" + "00"},
	{"AGENT_LIST", 0x40, AgentList{Agents: []AgentEntry{
		{ID: 1, State: StateRun, Name: "qm", Summary: "ok"},
		{ID: 2, State: StateWait, Name: "ci", Summary: ""},
	}}, "02" + "0100" + "02716d" + "026f6b" + "0202" + "026369" + "00"},
	{"AGENT_UPDATE", 0x41, AgentUpdate{AgentEntry{ID: 3, State: StateFail, Name: "db", Summary: "down"}},
		"0303" + "026462" + "04646f776e"},
	{"APPROVAL_REQ", 0x42, ApprovalReq{ID: 0x0102, Agent: 1, Prod: true, Title: "Go?", KV: []KV{{"WHY", "x"}}},
		"0201" + "01" + "01" + "03476f3f" + "01" + "03574859" + "0178"},
	{"APPROVAL_RESP", 0x43, ApprovalResp{ID: 0x0102, Decision: DecisionApprove, Note: "ok"}, "0201" + "01" + "026f6b"},
	{"AGENT_CMD", 0x44, AgentCmd{Agent: 1, Cmd: "restart"}, "01" + "0772657374617274"},
	{"APPROVAL_DONE", 0x46, ApprovalDone{ID: 0x0102, Outcome: OutcomeExpired}, "0201" + "03"},
	{"DETAIL_REQ", 0x45, DetailReq{What: 1, ID: 0x0102}, "01" + "0201"},
	{"NOTIFY", 0x50, Notify{Level: LevelWarn, Text: "hi"}, "01" + "026869"},
	{"BENCH_REQ", 0x60, BenchReq{Bytes: 65536, Chunk: 1024}, "00000100" + "0004"},
	{"BENCH_DATA", 0x61, BenchData{Data: []byte{0xaa, 0xbb}}, "aabb"},
	{"BENCH_DONE", 0x62, BenchDone{}, ""},
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func TestPayloadEncodings(t *testing.T) {
	for _, c := range msgCases {
		t.Run(c.name, func(t *testing.T) {
			if c.msg.Type() != c.typ {
				t.Errorf("type = %#02x, want %#02x", c.msg.Type(), c.typ)
			}
			got, err := c.msg.AppendPayload(nil)
			if err != nil {
				t.Fatal(err)
			}
			if hex.EncodeToString(got) != c.hex {
				t.Errorf("encoded %x, want %s", got, c.hex)
			}
		})
	}
}

func TestPayloadDecodings(t *testing.T) {
	for _, c := range msgCases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Decode(c.typ, mustHex(c.hex))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.msg) {
				t.Errorf("decoded %#v, want %#v", got, c.msg)
			}
		})
	}
}

func TestTruncatedPayloadsAreRejected(t *testing.T) {
	for _, c := range msgCases {
		if c.typ == TypeBenchData { // raw bytes: every length is valid
			continue
		}
		full := mustHex(c.hex)
		for n := 0; n < len(full); n++ {
			if _, err := Decode(c.typ, full[:n]); err == nil {
				t.Errorf("%s: %d of %d bytes accepted", c.name, n, len(full))
			}
		}
	}
}

func TestTrailingBytesAreRejected(t *testing.T) {
	for _, c := range msgCases {
		if c.typ == TypeBenchData {
			continue
		}
		if _, err := Decode(c.typ, append(mustHex(c.hex), 0x00)); err == nil {
			t.Errorf("%s: trailing byte accepted", c.name)
		}
	}
}

func TestUnknownTypeIsRejected(t *testing.T) {
	if _, err := Decode(0x7f, nil); err == nil {
		t.Error("unknown type accepted")
	}
}

func TestEncodeEnforcesDeviceLimits(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	tooMany := make([]AgentEntry, MaxAgents+1)
	bad := map[string]Payload{
		"input line 241":    InputLine{Text: long(241)},
		"notify 61":         Notify{Text: long(61)},
		"agent name 15":     AgentUpdate{AgentEntry{Name: long(15)}},
		"agent summary 41":  AgentUpdate{AgentEntry{Summary: long(41)}},
		"too many agents":   AgentList{Agents: tooMany},
		"approval title 49": ApprovalReq{Title: long(49)},
		"approval 5 kv":     ApprovalReq{KV: make([]KV, 5)},
		"kv key 13":         ApprovalReq{KV: []KV{{long(13), ""}}},
		"kv value 45":       ApprovalReq{KV: []KV{{"", long(45)}}},
		"note 241":          ApprovalResp{Note: long(241)},
		"cmd 241":           AgentCmd{Cmd: long(241)},
		"too many macros":   Macros{Macros: make([]Macro, MaxMacros+1)},
		"macro label 17":    Macros{Macros: []Macro{{Label: long(17)}}},
		"macro text 121":    Macros{Macros: []Macro{{Text: long(121)}}},
		"screen cell count": ScreenFull{Cols: 2, Rows: 2, Cells: make([]Cell, 3)},
	}
	for name, p := range bad {
		if _, err := p.AppendPayload(nil); err == nil {
			t.Errorf("%s: encoded without error", name)
		}
	}
	ok := map[string]Payload{
		"input line 240": InputLine{Text: long(240)},
		"notify 60":      Notify{Text: long(60)},
		"agent 14/40":    AgentUpdate{AgentEntry{Name: long(14), Summary: long(40)}},
		"approval max":   ApprovalReq{Title: long(48), KV: []KV{{long(12), long(44)}, {}, {}, {}}},
	}
	for name, p := range ok {
		if _, err := p.AppendPayload(nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDecodeEnforcesDeviceLimits(t *testing.T) {
	// The same limits hold on input, so a peer cannot overflow fixed buffers.
	line := append([]byte{241}, make([]byte, 241)...)
	if _, err := Decode(TypeInputLine, line); err == nil {
		t.Error("241-byte INPUT_LINE decoded")
	}
	notify := append([]byte{0, 61}, make([]byte, 61)...)
	if _, err := Decode(TypeNotify, notify); err == nil {
		t.Error("61-byte NOTIFY decoded")
	}
	if _, err := Decode(TypeApprovalReq, mustHex("0201"+"01"+"01"+"00"+"05"+"0000000000"+"0000000000")); err == nil {
		t.Error("APPROVAL_REQ with 5 KV lines decoded")
	}
	if _, err := Decode(TypeMacros, append([]byte{13}, make([]byte, 26)...)); err == nil {
		t.Error("MACROS with 13 entries decoded")
	}
	if _, err := Decode(TypeMacros, append([]byte{1, 0, 121}, make([]byte, 121)...)); err == nil {
		t.Error("MACROS with a 121-byte text decoded")
	}
}

func TestMessagePackingHeader(t *testing.T) {
	got, err := Append(nil, 3, Cursor{Col: 3, Row: 4, Visible: true})
	if err != nil {
		t.Fatal(err)
	}
	// type | chan | plen u16 LE | payload
	if want := "22" + "03" + "0300" + "030401"; hex.EncodeToString(got) != want {
		t.Errorf("packed %x, want %s", got, want)
	}
}

func TestSeveralMessagesShareOneFrame(t *testing.T) {
	buf, _ := Append(nil, 1, Ack{Seq: 9})
	buf, _ = Append(buf, 0, Ping{T: 5})
	buf, _ = Append(buf, 2, Close{})
	msgs, err := Parse(buf)
	if err != nil {
		t.Fatal(err)
	}
	want := []Msg{
		{Type: TypeAck, Chan: 1, Payload: []byte{9, 0}},
		{Type: TypePing, Chan: 0, Payload: []byte{5, 0, 0, 0}},
		{Type: TypeClose, Chan: 2, Payload: []byte{}},
	}
	if len(msgs) != len(want) {
		t.Fatalf("parsed %d messages, want %d", len(msgs), len(want))
	}
	for i := range want {
		if msgs[i].Type != want[i].Type || msgs[i].Chan != want[i].Chan ||
			hex.EncodeToString(msgs[i].Payload) != hex.EncodeToString(want[i].Payload) {
			t.Errorf("msg %d = %+v, want %+v", i, msgs[i], want[i])
		}
	}
}

func TestParseRejectsTruncatedFrames(t *testing.T) {
	buf, _ := Append(nil, 1, Ack{Seq: 9})
	buf, _ = Append(buf, 0, Ping{T: 5})
	for n := 1; n < len(buf); n++ {
		if n == 6 { // exactly the first message
			continue
		}
		if _, err := Parse(buf[:n]); err == nil {
			t.Errorf("%d of %d bytes parsed without error", n, len(buf))
		}
	}
	if msgs, err := Parse(nil); err != nil || len(msgs) != 0 {
		t.Errorf("empty frame: %v, %v; want no messages, no error", msgs, err)
	}
}
