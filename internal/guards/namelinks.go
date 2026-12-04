package guards

import "strings"

// NameLinks returns text with each [[name]] outside code replaced by the Markdown link [name](<target>), where
// resolve gives the target of the name. A name that resolve does not find stays as it is, and so does code.
func NameLinks(text string, resolve func(name string) (string, bool)) string {
	masked := maskCode(text)
	ms := wikiRE.FindAllStringSubmatchIndex(masked, -1)
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		name := strings.TrimSpace(masked[m[2]:m[3]])
		target, ok := resolve(name)
		if !ok {
			continue
		}
		text = text[:m[0]] + "[" + name + "](<" + target + ">)" + text[m[1]:]
	}
	return text
}
