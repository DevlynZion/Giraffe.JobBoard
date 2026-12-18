// Package paths knows where JobBoard keeps its user configuration, Solo instance data, program and
// Team service data on each operating system (Target-Platforms §2). On Linux and other Unix systems
// it follows XDG_CONFIG_HOME and XDG_DATA_HOME. When JOBBOARD_HOME is set, every location lives
// under that one folder instead, for tests and portable use.
package paths
