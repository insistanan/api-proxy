package clients

import (
	"errors"

	"insistanan/api-proxy/internal/clients/builtinskills"
	"insistanan/api-proxy/internal/clients/skills"
)

type BuiltinInstall struct {
	ID        string   `json:"id"`
	Revision  string   `json:"revision"`
	Targets   []string `json:"targets"`
	Overwrite bool     `json:"overwrite,omitempty"`
}

func (s *SkillsAPI) BuiltinList() (any, error) {
	type item struct {
		builtinskills.Package
		skills.BuiltinState
	}
	return s.withLocations(func(opts skills.LocationOptions) (any, error) {
		var result []item
		for _, p := range builtinskills.Catalog {
			info, err := skills.InspectBuiltin(opts, p.ID, p.Version)
			if err != nil {
				return nil, err
			}
			result = append(result, item{p, info})
		}
		return result, nil
	})
}

func (s *SkillsAPI) InstallBuiltin(req BuiltinInstall) (any, error) {
	return s.withManagedLocations(func(opts skills.LocationOptions, locations map[string]skills.Location) (any, error) {
		targets, err := skillTargetLocations(locations, req.Targets, "")
		if err != nil {
			return nil, err
		}
		for _, p := range builtinskills.Catalog {
			if p.ID != req.ID {
				continue
			}
			files, err := p.Files()
			if err != nil {
				return nil, err
			}
			err = skills.InstallBuiltin(opts, targets, p.ID, p.Version, req.Revision, files, req.Overwrite)
			return p, err
		}
		return nil, errors.New("未知内置技能")
	})
}
