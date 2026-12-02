// Package conf reads khaos.conf, the host's settings. The file is bash (khaos-nodes.sh
// and khaos-setup.sh source it), so conf reads only the part of bash it's written in:
// plain assignments of words, quoted strings and arrays, and comments. Anything else
// (expansions, commands) is refused with its line, never run.
package conf
