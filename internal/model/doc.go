// Package model has the types khaos's commands share. Each is made only by its Parse
// function, which holds its validation rule, so a value of one is valid by construction:
// input is parsed once, at the edge (cli, gate), and never checked again.
package model
