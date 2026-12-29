package job

import "io"

// plainWriter writes to w with ANSI escape sequences removed, so a job's
// log stays plain text while the terminal gets color. It keeps its place
// across writes, since a sequence can arrive split between two of them.
type plainWriter struct {
	w     io.Writer
	state escState
}

type escState int

const (
	escText   escState = iota
	escStart           // after ESC
	escCSI             // inside ESC [ ..., ended by a byte in 0x40-0x7e
	escOSC             // inside ESC ] ..., ended by BEL or ESC \
	escOSCEnd          // ESC seen inside an OSC
	escNF              // ESC + intermediates (0x20-0x2f), e.g. ESC ( B
)

// Write drops escape sequences from b and writes the rest. It reports
// all of b as written, as io.MultiWriter requires.
func (p *plainWriter) Write(b []byte) (int, error) {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		switch p.state {
		case escText:
			if c == 0x1b {
				p.state = escStart
				continue
			}
			out = append(out, c)
		case escStart:
			switch c {
			case '[':
				p.state = escCSI
			case ']':
				p.state = escOSC
			default:
				if c >= 0x20 && c <= 0x2f {
					p.state = escNF
				} else {
					p.state = escText
				}
			}
		case escNF:
			if c >= 0x30 && c <= 0x7e {
				p.state = escText
			}
		case escCSI:
			if c >= 0x40 && c <= 0x7e {
				p.state = escText
			}
		case escOSC:
			switch c {
			case 0x07:
				p.state = escText
			case 0x1b:
				p.state = escOSCEnd
			}
		case escOSCEnd:
			p.state = escText
		}
	}
	if _, err := p.w.Write(out); err != nil {
		return 0, err
	}
	return len(b), nil
}
