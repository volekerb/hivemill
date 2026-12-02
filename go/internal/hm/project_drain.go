package hm

import (
	"fmt"
	"slices"
	"strings"
)

// undrained are the projects of ids that are not in drain mode.
func (r *Runner) undrained(ids []string) []string {
	return slices.DeleteFunc(slices.Clone(ids), r.ProjectDraining)
}

// checkProject refuses a project id the factory does not know.
func (r *Runner) checkProject(id string) error {
	ids, err := r.Store.ProjectIDs()
	if err != nil {
		return err
	}
	for _, x := range ids {
		if x == id {
			return nil
		}
	}
	return fmt.Errorf("%w: no project %q (known: %s)", ErrRefused, id, strings.Join(ids, ", "))
}

// ProjectDraining reports drain mode of one project: no new runs for it, active runs finish.
func (r *Runner) ProjectDraining(project string) bool {
	return project != "" && r.Store.Meta("drain:"+project) == "on"
}

// SetProjectDrain turns drain mode of one project on or off.
func (r *Runner) SetProjectDrain(project string, on bool) error {
	if err := r.checkProject(project); err != nil {
		return err
	}
	v := "off"
	if on {
		v = "on"
	}
	return r.Store.SetMeta("drain:"+project, v)
}

// DrainedProjects are the projects in drain mode.
func (r *Runner) DrainedProjects() []string {
	ids, err := r.Store.ProjectIDs()
	if err != nil {
		return nil
	}
	var out []string
	for _, id := range ids {
		if r.ProjectDraining(id) {
			out = append(out, id)
		}
	}
	return out
}
