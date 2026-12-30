package install

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
	"github.com/jctanner/lax/internal/utils"
	"gopkg.in/yaml.v3"
)

var collectionName = regexp.MustCompile(`^[a-zA-Z0-9_]+\.[a-zA-Z0-9_]+$`)

var roleName = regexp.MustCompile(`^[a-zA-Z0-9_-]+\.[a-zA-Z0-9_-]+$`)

func requirement(kind repository.Kind, name, version string) (utils.InstallSpec, error) {
	name, inline, hasVersion := strings.Cut(strings.TrimSpace(name), ":")
	valid := collectionName
	if kind == repository.Roles {
		valid = roleName
	}
	if !valid.MatchString(name) {
		return utils.InstallSpec{}, fmt.Errorf("expected namespace.name, got %q", name)
	}
	if hasVersion {
		if version != "" || strings.TrimSpace(inline) == "" {
			return utils.InstallSpec{}, fmt.Errorf("provide one version for %s", name)
		}
		version = inline
	}
	ns, short, _ := strings.Cut(name, ".")
	return utils.InstallSpec{Namespace: ns, Name: short, Version: strings.TrimSpace(version)}, nil
}

type requests map[repository.Kind][]utils.InstallSpec

func requirements(kind repository.Kind, k *types.CmdKwargs, args []string) (requests, error) {
	if k.Namespace != "" || k.Name != "" {
		if len(args) > 0 || k.Namespace == "" || k.Name == "" {
			return nil, fmt.Errorf("use --namespace and --name together without positional names")
		}
		args = []string{k.Namespace + "." + k.Name}
	}
	if k.RequirementsFile != "" {
		if len(args) > 0 || k.Version != "" {
			return nil, fmt.Errorf("use -r without package names or --version")
		}
		f, err := os.Open(k.RequirementsFile)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		roots, err := readRequirements(f, kind)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k.RequirementsFile, err)
		}
		return roots, nil
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("specify a package or -r requirements.yml")
	}
	if k.Version != "" && len(args) > 1 {
		return nil, fmt.Errorf("use name:version for multiple packages")
	}
	var roots []utils.InstallSpec
	for _, arg := range args {
		spec, err := requirement(kind, arg, k.Version)
		if err != nil {
			return nil, err
		}
		roots = append(roots, spec)
	}
	return requests{kind: roots}, nil
}

func readRequirements(r io.Reader, kind repository.Kind) (requests, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(r)
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(yaml.Node)); err != io.EOF {
		return nil, fmt.Errorf("expected a single YAML document")
	}
	sections := map[repository.Kind][]yaml.Node{}
	root := doc.Content[0]
	if root.Kind == yaml.SequenceNode {
		var roles []yaml.Node
		if err := root.Decode(&roles); err != nil {
			return nil, err
		}
		sections[repository.Roles] = roles
	} else if err := root.Decode(&sections); err != nil {
		return nil, err
	}
	result := requests{}
	for section, nodes := range sections {
		if section != repository.Collections && section != repository.Roles {
			return nil, fmt.Errorf("unknown requirements section %q", section)
		}
		if kind != "" && section != kind || len(nodes) == 0 {
			continue
		}
		specs, err := parseSection(section, nodes)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", section, err)
		}
		result[section] = specs
	}
	if len(result) == 0 {
		if kind == "" {
			return nil, fmt.Errorf("expected a non-empty collections or roles list")
		}
		return nil, fmt.Errorf("no matching requirements for %s", kind)
	}
	return result, nil
}

func parseSection(section repository.Kind, nodes []yaml.Node) ([]utils.InstallSpec, error) {
	var roots []utils.InstallSpec
	for i, node := range nodes {
		var name, version string
		switch node.Kind {
		case yaml.ScalarNode:
			name = node.Value
		case yaml.MappingNode:
			var fields map[string]string
			if err := node.Decode(&fields); err != nil {
				return nil, err
			}
			if src, ok := fields["src"]; ok && section == repository.Roles {
				if fields["name"] != "" && fields["name"] != src {
					return nil, fmt.Errorf("entry %d: role aliases are unsupported", i)
				}
				fields["name"] = src
				delete(fields, "src")
			}
			for key := range fields {
				if key != "name" && key != "version" && key != "type" {
					return nil, fmt.Errorf("entry %d: unsupported field %q", i, key)
				}
			}
			if kind, ok := fields["type"]; ok && kind != "galaxy" {
				return nil, fmt.Errorf("entry %d: unsupported type %q", i, kind)
			}
			name, version = fields["name"], fields["version"]
		default:
			return nil, fmt.Errorf("entry %d: expected a name or mapping", i)
		}
		spec, err := requirement(section, name, version)
		if err != nil {
			return nil, fmt.Errorf("entry %d: %w", i, err)
		}
		roots = append(roots, spec)
	}
	return roots, nil
}
