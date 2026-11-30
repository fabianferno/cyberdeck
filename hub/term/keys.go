package term

import "github.com/fabianferno/cyberdeck/hub/proto"

// KeyBytes translates an INPUT_KEY into the bytes a terminal would send.
// appCursor selects the arrow-key encoding programs like vim ask for.
func KeyBytes(key, mods uint8, appCursor bool) []byte {
	var out []byte
	switch {
	case key >= 0x20 && key < 0x7F:
		c := key
		if mods&proto.ModCtrl != 0 {
			switch {
			case c >= 'a' && c <= 'z':
				c -= 'a' - 1
			case c >= '@' && c <= '_':
				c -= '@'
			case c == ' ':
				c = 0
			case c == '?':
				c = 0x7F
			default:
				return nil
			}
		}
		out = []byte{c}
	case key == proto.KeyTab, key == proto.KeyEnter, key == proto.KeyEsc, key == proto.KeyBackspace:
		out = []byte{key}
	case key >= proto.KeyUp && key <= proto.KeyRight:
		dir := "ABDC"[key-proto.KeyUp]
		if appCursor {
			out = []byte{0x1b, 'O', dir}
		} else {
			out = []byte{0x1b, '[', dir}
		}
	case key == proto.KeyHome:
		out = []byte("\x1b[H")
	case key == proto.KeyEnd:
		out = []byte("\x1b[F")
	case key == proto.KeyPageUp:
		out = []byte("\x1b[5~")
	case key == proto.KeyPageDown:
		out = []byte("\x1b[6~")
	case key == proto.KeyDelete:
		out = []byte("\x1b[3~")
	case key == proto.KeyInsert:
		out = []byte("\x1b[2~")
	default:
		return nil
	}
	if mods&proto.ModAlt != 0 {
		out = append([]byte{0x1b}, out...)
	}
	return out
}
