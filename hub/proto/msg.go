package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Message types (docs/PROTOCOL.md §3).
const (
	TypePing         = 0x01
	TypePong         = 0x02
	TypeAck          = 0x03
	TypeResume       = 0x04
	TypeSession      = 0x05
	TypeOpen         = 0x10
	TypeClose        = 0x11
	TypeScreenFull   = 0x20
	TypeScreenDiff   = 0x21
	TypeCursor       = 0x22
	TypeInputLine    = 0x30
	TypeInputKey     = 0x31
	TypeMacros       = 0x32
	TypeAgentList    = 0x40
	TypeAgentUpdate  = 0x41
	TypeApprovalReq  = 0x42
	TypeApprovalResp = 0x43
	TypeAgentCmd     = 0x44
	TypeDetailReq    = 0x45
	TypeApprovalDone = 0x46
	TypeNotify       = 0x50
	TypeBenchReq     = 0x60
	TypeBenchData    = 0x61
	TypeBenchDone    = 0x62
)

// Channel kinds for OPEN.
const (
	KindTerm   = 1
	KindAgents = 2
	KindChat   = 3
	KindLogs   = 4
	KindBench  = 5
)

// Agent states.
const (
	StateRun  = 0
	StateIdle = 1
	StateWait = 2
	StateFail = 3
	StateDone = 4
)

// APPROVAL_RESP decisions.
const (
	DecisionDeny    = 0
	DecisionApprove = 1
	DecisionSnooze  = 2
)

// APPROVAL_DONE outcomes.
const (
	OutcomeDenied    = 0
	OutcomeApproved  = 1
	OutcomeSnoozed   = 2
	OutcomeExpired   = 3
	OutcomeWithdrawn = 4 // the agent no longer needs it
)

// DETAIL_REQ subjects.
const (
	DetailAgent    = 1
	DetailApproval = 2
)

// NOTIFY levels.
const (
	LevelInfo = 0
	LevelWarn = 1
	LevelErr  = 2
)

// INPUT_KEY key codes. Printable ASCII (0x20-0x7E) is sent as itself; with
// ModCtrl a letter becomes its control code (^C = 'c' + ModCtrl).
const (
	KeyTab       = 0x09
	KeyEnter     = 0x0D
	KeyEsc       = 0x1B
	KeyBackspace = 0x7F
	KeyUp        = 0x80
	KeyDown      = 0x81
	KeyLeft      = 0x82
	KeyRight     = 0x83
	KeyHome      = 0x84
	KeyEnd       = 0x85
	KeyPageUp    = 0x86
	KeyPageDown  = 0x87
	KeyDelete    = 0x88
	KeyInsert    = 0x89
)

// INPUT_KEY modifier bits.
const (
	ModCtrl  = 0x01
	ModAlt   = 0x02
	ModShift = 0x04
)

// Size limits. They are enforced when encoding and when decoding so the PSP
// can use fixed buffers.
const (
	MaxInputLine     = 240
	MaxNotify        = 60
	MaxAgents        = 32
	MaxAgentName     = 14
	MaxAgentSummary  = 40
	MaxApprovalTitle = 48
	MaxApprovalKV    = 4
	MaxKVKey         = 12
	MaxKVValue       = 44
	MaxNote          = 240
	MaxCmd           = 240
	MaxMacros        = 12
	MaxMacroLabel    = 16
	MaxMacroText     = 120
)

var errMalformed = errors.New("proto: malformed message")

// Msg is one undecoded message from a frame. Payload aliases the frame buffer.
type Msg struct {
	Type    uint8
	Chan    uint8
	Payload []byte
}

// Payload is a typed message body.
type Payload interface {
	Type() uint8
	AppendPayload(dst []byte) ([]byte, error)
}

// Append packs one message onto a frame plaintext:
// type u8 | chan u8 | plen u16 | payload.
func Append(dst []byte, ch uint8, p Payload) ([]byte, error) {
	start := len(dst)
	dst = append(dst, p.Type(), ch, 0, 0)
	out, err := p.AppendPayload(dst)
	if err != nil {
		return dst[:start], err
	}
	plen := len(out) - start - 4
	if plen > 0xFFFF {
		return dst[:start], ErrTooLarge
	}
	binary.LittleEndian.PutUint16(out[start+2:], uint16(plen))
	return out, nil
}

// Parse splits a frame plaintext into its messages.
func Parse(plain []byte) ([]Msg, error) {
	var msgs []Msg
	for len(plain) > 0 {
		if len(plain) < 4 {
			return nil, errMalformed
		}
		plen := int(binary.LittleEndian.Uint16(plain[2:]))
		if len(plain) < 4+plen {
			return nil, errMalformed
		}
		msgs = append(msgs, Msg{Type: plain[0], Chan: plain[1], Payload: plain[4 : 4+plen]})
		plain = plain[4+plen:]
	}
	return msgs, nil
}

// reader consumes a payload; any short read latches bad.
type reader struct {
	b   []byte
	bad bool
}

func (r *reader) take(n int) []byte {
	if r.bad || len(r.b) < n {
		r.bad = true
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) u8() uint8 {
	if b := r.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (r *reader) u16() uint16 {
	if b := r.take(2); b != nil {
		return binary.LittleEndian.Uint16(b)
	}
	return 0
}

func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

// str reads len u8 + bytes, rejecting anything longer than max.
func (r *reader) str(max int) string {
	n := int(r.u8())
	if n > max {
		r.bad = true
	}
	return string(r.take(n))
}

// done reports an error unless the payload was consumed exactly.
func (r *reader) done() error {
	if r.bad || len(r.b) != 0 {
		return errMalformed
	}
	return nil
}

func appendStr(dst []byte, s string, max int, what string) ([]byte, error) {
	if len(s) > max {
		return dst, fmt.Errorf("proto: %s is %d bytes, limit %d", what, len(s), max)
	}
	dst = append(dst, uint8(len(s)))
	return append(dst, s...), nil
}

type Ping struct{ T uint32 }
type Pong struct{ T uint32 }
type Ack struct{ Seq uint16 }
type Resume struct{ SessionID [16]byte }

// Session tells the PSP which session its shell lives in (sent when the
// session is created, and in answer to RESUME). Resumed reports whether a
// RESUME found the session; if not, this is a new, empty session.
type Session struct {
	SessionID [16]byte
	Resumed   bool
}
type Open struct{ Kind uint8 }
type Close struct{}
type Cursor struct {
	Col, Row uint8
	Visible  bool
}
type InputLine struct{ Text string }
type InputKey struct{ Key, Mods uint8 }

// Macro is one entry of the TERM macros menu: a label and the command line
// it puts into the PSP's line editor (printable ASCII).
type Macro struct{ Label, Text string }

// Macros carries the hub's TERM macros (sent once after OPEN(TERM)).
type Macros struct{ Macros []Macro }
type AgentEntry struct {
	ID, State uint8
	Name      string
	Summary   string
}
type AgentList struct{ Agents []AgentEntry }
type AgentUpdate struct{ AgentEntry }
type KV struct{ K, V string }
type ApprovalReq struct {
	ID    uint16
	Agent uint8
	Prod  bool
	Title string
	KV    []KV
}
type ApprovalResp struct {
	ID       uint16
	Decision uint8
	Note     string
}
type AgentCmd struct {
	Agent uint8
	Cmd   string
}
type DetailReq struct {
	What uint8
	ID   uint16
}

// ApprovalDone removes an approval from the PSP's queue.
type ApprovalDone struct {
	ID      uint16
	Outcome uint8
}
type Notify struct {
	Level uint8
	Text  string
}
type BenchReq struct {
	Bytes uint32
	Chunk uint16
}
type BenchData struct{ Data []byte }
type BenchDone struct{}

func (Ping) Type() uint8         { return TypePing }
func (Pong) Type() uint8         { return TypePong }
func (Ack) Type() uint8          { return TypeAck }
func (Resume) Type() uint8       { return TypeResume }
func (Session) Type() uint8      { return TypeSession }
func (Open) Type() uint8         { return TypeOpen }
func (Close) Type() uint8        { return TypeClose }
func (ScreenFull) Type() uint8   { return TypeScreenFull }
func (ScreenDiff) Type() uint8   { return TypeScreenDiff }
func (Cursor) Type() uint8       { return TypeCursor }
func (InputLine) Type() uint8    { return TypeInputLine }
func (InputKey) Type() uint8     { return TypeInputKey }
func (Macros) Type() uint8       { return TypeMacros }
func (AgentList) Type() uint8    { return TypeAgentList }
func (AgentUpdate) Type() uint8  { return TypeAgentUpdate }
func (ApprovalReq) Type() uint8  { return TypeApprovalReq }
func (ApprovalResp) Type() uint8 { return TypeApprovalResp }
func (AgentCmd) Type() uint8     { return TypeAgentCmd }
func (DetailReq) Type() uint8    { return TypeDetailReq }
func (ApprovalDone) Type() uint8 { return TypeApprovalDone }
func (Notify) Type() uint8       { return TypeNotify }
func (BenchReq) Type() uint8     { return TypeBenchReq }
func (BenchData) Type() uint8    { return TypeBenchData }
func (BenchDone) Type() uint8    { return TypeBenchDone }

func boolByte(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

func (m Ping) AppendPayload(dst []byte) ([]byte, error) {
	return binary.LittleEndian.AppendUint32(dst, m.T), nil
}
func (m Pong) AppendPayload(dst []byte) ([]byte, error) {
	return binary.LittleEndian.AppendUint32(dst, m.T), nil
}
func (m Ack) AppendPayload(dst []byte) ([]byte, error) {
	return binary.LittleEndian.AppendUint16(dst, m.Seq), nil
}
func (m Resume) AppendPayload(dst []byte) ([]byte, error) { return append(dst, m.SessionID[:]...), nil }
func (m Session) AppendPayload(dst []byte) ([]byte, error) {
	return append(append(dst, m.SessionID[:]...), boolByte(m.Resumed)), nil
}
func (m Open) AppendPayload(dst []byte) ([]byte, error) { return append(dst, m.Kind), nil }
func (Close) AppendPayload(dst []byte) ([]byte, error)  { return dst, nil }
func (m Cursor) AppendPayload(dst []byte) ([]byte, error) {
	return append(dst, m.Col, m.Row, boolByte(m.Visible)), nil
}
func (m InputLine) AppendPayload(dst []byte) ([]byte, error) {
	return appendStr(dst, m.Text, MaxInputLine, "input line")
}
func (m InputKey) AppendPayload(dst []byte) ([]byte, error) { return append(dst, m.Key, m.Mods), nil }

func (m Macros) AppendPayload(dst []byte) ([]byte, error) {
	if len(m.Macros) > MaxMacros {
		return dst, fmt.Errorf("proto: %d macros, limit %d", len(m.Macros), MaxMacros)
	}
	dst = append(dst, uint8(len(m.Macros)))
	var err error
	for _, e := range m.Macros {
		if dst, err = appendStr(dst, e.Label, MaxMacroLabel, "macro label"); err != nil {
			return dst, err
		}
		if dst, err = appendStr(dst, e.Text, MaxMacroText, "macro text"); err != nil {
			return dst, err
		}
	}
	return dst, nil
}

func (e AgentEntry) appendTo(dst []byte) ([]byte, error) {
	dst = append(dst, e.ID, e.State)
	dst, err := appendStr(dst, e.Name, MaxAgentName, "agent name")
	if err != nil {
		return dst, err
	}
	return appendStr(dst, e.Summary, MaxAgentSummary, "agent summary")
}

func (m AgentList) AppendPayload(dst []byte) ([]byte, error) {
	if len(m.Agents) > MaxAgents {
		return dst, fmt.Errorf("proto: %d agents, limit %d", len(m.Agents), MaxAgents)
	}
	dst = append(dst, uint8(len(m.Agents)))
	var err error
	for _, e := range m.Agents {
		if dst, err = e.appendTo(dst); err != nil {
			return dst, err
		}
	}
	return dst, nil
}

func (m AgentUpdate) AppendPayload(dst []byte) ([]byte, error) { return m.AgentEntry.appendTo(dst) }

func (m ApprovalReq) AppendPayload(dst []byte) ([]byte, error) {
	if len(m.KV) > MaxApprovalKV {
		return dst, fmt.Errorf("proto: %d approval detail lines, limit %d", len(m.KV), MaxApprovalKV)
	}
	dst = binary.LittleEndian.AppendUint16(dst, m.ID)
	dst = append(dst, m.Agent, boolByte(m.Prod))
	dst, err := appendStr(dst, m.Title, MaxApprovalTitle, "approval title")
	if err != nil {
		return dst, err
	}
	dst = append(dst, uint8(len(m.KV)))
	for _, kv := range m.KV {
		if dst, err = appendStr(dst, kv.K, MaxKVKey, "approval key"); err != nil {
			return dst, err
		}
		if dst, err = appendStr(dst, kv.V, MaxKVValue, "approval value"); err != nil {
			return dst, err
		}
	}
	return dst, nil
}

func (m ApprovalResp) AppendPayload(dst []byte) ([]byte, error) {
	dst = binary.LittleEndian.AppendUint16(dst, m.ID)
	dst = append(dst, m.Decision)
	return appendStr(dst, m.Note, MaxNote, "approval note")
}

func (m AgentCmd) AppendPayload(dst []byte) ([]byte, error) {
	return appendStr(append(dst, m.Agent), m.Cmd, MaxCmd, "agent command")
}

func (m DetailReq) AppendPayload(dst []byte) ([]byte, error) {
	return binary.LittleEndian.AppendUint16(append(dst, m.What), m.ID), nil
}

func (m ApprovalDone) AppendPayload(dst []byte) ([]byte, error) {
	if m.Outcome > OutcomeWithdrawn {
		return dst, fmt.Errorf("proto: approval outcome %d", m.Outcome)
	}
	return append(binary.LittleEndian.AppendUint16(dst, m.ID), m.Outcome), nil
}

func (m Notify) AppendPayload(dst []byte) ([]byte, error) {
	return appendStr(append(dst, m.Level), m.Text, MaxNotify, "notification")
}

func (m BenchReq) AppendPayload(dst []byte) ([]byte, error) {
	dst = binary.LittleEndian.AppendUint32(dst, m.Bytes)
	return binary.LittleEndian.AppendUint16(dst, m.Chunk), nil
}

func (m BenchData) AppendPayload(dst []byte) ([]byte, error) { return append(dst, m.Data...), nil }
func (BenchDone) AppendPayload(dst []byte) ([]byte, error)   { return dst, nil }

func (r *reader) agentEntry() AgentEntry {
	return AgentEntry{ID: r.u8(), State: r.u8(), Name: r.str(MaxAgentName), Summary: r.str(MaxAgentSummary)}
}

// Decode parses one message payload. Decoded values do not alias payload.
func Decode(typ uint8, payload []byte) (Payload, error) {
	r := &reader{b: payload}
	var p Payload
	switch typ {
	case TypePing:
		p = Ping{T: r.u32()}
	case TypePong:
		p = Pong{T: r.u32()}
	case TypeAck:
		p = Ack{Seq: r.u16()}
	case TypeResume:
		var m Resume
		copy(m.SessionID[:], r.take(16))
		p = m
	case TypeSession:
		var m Session
		copy(m.SessionID[:], r.take(16))
		switch r.u8() {
		case 0:
		case 1:
			m.Resumed = true
		default:
			r.bad = true
		}
		p = m
	case TypeOpen:
		p = Open{Kind: r.u8()}
	case TypeClose:
		p = Close{}
	case TypeScreenFull:
		p = r.screenFull()
	case TypeScreenDiff:
		p = r.screenDiff()
	case TypeCursor:
		p = Cursor{Col: r.u8(), Row: r.u8(), Visible: r.u8() != 0}
	case TypeInputLine:
		p = InputLine{Text: r.str(MaxInputLine)}
	case TypeInputKey:
		p = InputKey{Key: r.u8(), Mods: r.u8()}
	case TypeMacros:
		var m Macros
		n := int(r.u8())
		if n > MaxMacros {
			return nil, errMalformed
		}
		for i := 0; i < n && !r.bad; i++ {
			m.Macros = append(m.Macros, Macro{Label: r.str(MaxMacroLabel), Text: r.str(MaxMacroText)})
		}
		p = m
	case TypeAgentList:
		var m AgentList
		n := int(r.u8())
		if n > MaxAgents {
			return nil, errMalformed
		}
		for i := 0; i < n && !r.bad; i++ {
			m.Agents = append(m.Agents, r.agentEntry())
		}
		p = m
	case TypeAgentUpdate:
		p = AgentUpdate{r.agentEntry()}
	case TypeApprovalReq:
		m := ApprovalReq{ID: r.u16(), Agent: r.u8(), Prod: r.u8() != 0, Title: r.str(MaxApprovalTitle)}
		n := int(r.u8())
		if n > MaxApprovalKV {
			return nil, errMalformed
		}
		for i := 0; i < n && !r.bad; i++ {
			m.KV = append(m.KV, KV{K: r.str(MaxKVKey), V: r.str(MaxKVValue)})
		}
		p = m
	case TypeApprovalResp:
		p = ApprovalResp{ID: r.u16(), Decision: r.u8(), Note: r.str(MaxNote)}
	case TypeAgentCmd:
		p = AgentCmd{Agent: r.u8(), Cmd: r.str(MaxCmd)}
	case TypeDetailReq:
		p = DetailReq{What: r.u8(), ID: r.u16()}
	case TypeApprovalDone:
		m := ApprovalDone{ID: r.u16(), Outcome: r.u8()}
		if m.Outcome > OutcomeWithdrawn {
			r.bad = true
		}
		p = m
	case TypeNotify:
		p = Notify{Level: r.u8(), Text: r.str(MaxNotify)}
	case TypeBenchReq:
		p = BenchReq{Bytes: r.u32(), Chunk: r.u16()}
	case TypeBenchData:
		p = BenchData{Data: append([]byte(nil), r.take(len(r.b))...)}
	case TypeBenchDone:
		p = BenchDone{}
	default:
		return nil, fmt.Errorf("proto: unknown message type %#02x", typ)
	}
	if err := r.done(); err != nil {
		return nil, err
	}
	return p, nil
}
