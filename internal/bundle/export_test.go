package bundle

import "os/exec"

var (
	ResolveWithinString            = resolveWithin[string]
	ReadInstalledStateWithResolver = readInstalledState
	VolumeWorktree                 = volumeWorktree
	GitTopLevel                    = gitTopLevel
)

type Worktree = worktree

func (w worktree) Paths() (repo, dir string) { return w.repo, w.dir }

func (l Launch) WithStart(start func(*exec.Cmd) error) Launch {
	l.start = start
	return l
}

// ReadState reads a canonical worktree at or under the repo through convergence.read_state.
func ReadState(s *Session, workDir string) (State, error) {
	if s.failed != nil {
		return State{}, s.failed
	}
	root := s.cmd.Dir
	paths, err := resolveWithin(s.ctx, 0, func() (worktree, error) { return resolveWorktree(s.ctx, root, workDir) })
	if err != nil {
		if s.ctx.Err() != nil {
			return State{}, s.broken(err)
		}
		return State{}, err
	}
	return readResolvedState(s, paths.dir)
}
