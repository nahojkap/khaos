// Package model has the types khaos's commands share. Each is made only by its Parse
// function, which holds its validation rule, so a value of one is valid by construction:
// input is parsed once, at the edge (cli, gate), and never checked again.
//
// The rules are those of khaos-nodes.sh; both run side by side during the port.
package model
