package tqlgen

import (
	"bytes"
	"reflect"
	"testing"
)

func TestIndexedRoleResolutionMatchesScan(t *testing.T) {
	schema, _ := roleLookupFixture(64, 16, 4)
	root := schema.Relations[0].Name
	// The first entity wins over a later entity and a relation player.
	schema.Entities[0].Plays = append(schema.Entities[0].Plays, PlaysSpec{Relation: root, Role: "target-1"})
	schema.Relations[0].Plays = append(schema.Relations[0].Plays, PlaysSpec{Relation: root, Role: "target-1"})
	// A relation player is used when no entity plays the role.
	schema.Entities[63].Plays = schema.Entities[63].Plays[:len(schema.Entities[63].Plays)-2]
	schema.Relations[0].Plays = append(schema.Relations[0].Plays, PlaysSpec{Relation: root, Role: "target-14"})
	// The leaf's renamed role resolves the inherited parent role.
	schema.Relations[3].Relates[0] = RelatesSpec{Role: "renamed", AsParent: "target-0"}
	leaf := schema.Relations[3]

	var scanWarnings, indexWarnings bytes.Buffer
	scan := newRenderer(schema, RenderConfig{WarnWriter: &scanWarnings})
	indexed := newRenderer(schema, RenderConfig{WarnWriter: &indexWarnings})
	if !indexed.needsRolePlayerIndex() {
		t.Fatal("large inherited-role schema did not select the index")
	}
	indexed.rolePlayers = buildRolePlayerIndex(schema, indexed.cfg.SkipAbstract)
	for _, role := range leaf.Relates {
		if got, want := indexed.findRolePlayer(leaf, role), scan.findRolePlayer(leaf, role); got != want {
			t.Errorf("%s: indexed player %q, scan player %q", role.Role, got, want)
		}
	}
	if got := indexed.findRolePlayer(leaf, leaf.Relates[1]); got != schema.Entities[0].Name {
		t.Errorf("first declaration lost: %q", got)
	}
	if got := indexed.findRolePlayer(leaf, leaf.Relates[14]); got != schema.Relations[0].Name {
		t.Errorf("relation player lost: %q", got)
	}
	if got := indexed.findRolePlayer(leaf, leaf.Relates[15]); got != "" {
		t.Errorf("unresolved role acquired player: %q", got)
	}
	if got := indexed.findRolePlayer(leaf, leaf.Relates[0]); got != schema.Entities[63].Name {
		t.Errorf("renamed inherited role: %q", got)
	}
	if got, want := indexed.buildRelationCtx(leaf), scan.buildRelationCtx(leaf); !reflect.DeepEqual(got, want) {
		t.Errorf("generated relation context differs:\nindexed: %#v\nscan: %#v", got, want)
	}
	if indexWarnings.String() != scanWarnings.String() || indexWarnings.Len() == 0 {
		t.Errorf("warnings differ: indexed %q; scan %q", indexWarnings.String(), scanWarnings.String())
	}
	var indexedGo, scannedGo bytes.Buffer
	indexCfg := DefaultConfig()
	indexCfg.WarnWriter = &indexWarnings
	scanCfg := DefaultConfig()
	scanCfg.WarnWriter = &scanWarnings
	indexWarnings.Reset()
	scanWarnings.Reset()
	if err := Render(&indexedGo, schema, indexCfg); err != nil {
		t.Fatal(err)
	}
	if err := renderWithRolePlayerIndex(&scannedGo, schema, scanCfg, false); err != nil {
		t.Fatal(err)
	}
	if indexedGo.String() != scannedGo.String() || indexWarnings.String() != scanWarnings.String() || indexWarnings.Len() == 0 {
		t.Errorf("complete Render output/warnings differ: indexed warnings %q; scan warnings %q", indexWarnings.String(), scanWarnings.String())
	}
}

func TestSmallRoleResolutionSkipsIndex(t *testing.T) {
	for _, tc := range []struct{ types, roles, depth int }{
		{16, 16, 4}, {64, 4, 4}, {64, 16, 1},
	} {
		schema, _ := roleLookupFixture(tc.types, tc.roles, tc.depth)
		if newRenderer(schema, DefaultConfig()).needsRolePlayerIndex() {
			t.Errorf("indexed small workload %+v", tc)
		}
	}
	schema, _ := roleLookupFixture(64, 16, 4)
	schema.Relations[3].Abstract = true
	if newRenderer(schema, DefaultConfig()).needsRolePlayerIndex() {
		t.Error("indexed a skipped abstract relation")
	}
}

func TestInheritedRolePlayersInGeneratedModelsAndRegistry(t *testing.T) {
	schema := &ParsedSchema{
		Entities: []EntitySpec{
			{Name: "actor", Abstract: true, Plays: []PlaysSpec{{Relation: "ownership", Role: "owner"}}},
			{Name: "person", Parent: "actor"},
		},
		Relations: []RelationSpec{
			{Name: "ownership", Relates: []RelatesSpec{{Role: "owner"}}},
			{Name: "control", Parent: "ownership", Relates: []RelatesSpec{{Role: "manager", AsParent: "owner"}}},
			{Name: "authority", Parent: "control"},
			{Name: "team", Abstract: true, Plays: []PlaysSpec{{Relation: "control", Role: "manager"}}},
			{Name: "group", Parent: "team"},
		},
	}
	for range 2 {
		if err := schema.AccumulateInheritance(); err != nil {
			t.Fatal(err)
		}
	}
	if len(schema.Entities[1].Plays) != 0 || len(schema.Relations[4].Plays) != 0 {
		t.Fatal("inherited roles must not replace explicit declarations")
	}
	var out bytes.Buffer
	if err := Render(&out, schema, DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if !containsCode(out.String(), "Owner *Person") || !containsCode(out.String(), "Manager *Group") {
		t.Fatalf("model references a skipped player:\n%s", out.String())
	}
	compileGenerated(t, out.String())
	registry := BuildRegistryData(schema, RegistryConfig{SkipAbstract: true})
	if got := registry.RelationSchema[0]; got.Name != "authority" || !reflect.DeepEqual(got.Roles[0].PlayerTypes, []string{"group", "person"}) {
		t.Fatalf("inherited players = %+v", got)
	}
}

func TestConcreteRolePlayerDoesNotNarrowToSubtype(t *testing.T) {
	for _, childFirst := range []bool{true, false} {
		schema := &ParsedSchema{
			Entities: []EntitySpec{
				{Name: "student", Parent: "person"},
				{Name: "person", Plays: []PlaysSpec{{Relation: "assignment", Role: "holder"}}},
			},
			Relations: []RelationSpec{
				{Name: "assignment", Relates: []RelatesSpec{{Role: "holder"}, {Role: "source"}}},
				{Name: "special-contract", Parent: "contract"},
				{Name: "contract", Plays: []PlaysSpec{{Relation: "assignment", Role: "source"}}},
			},
		}
		if !childFirst {
			schema.Entities[0], schema.Entities[1] = schema.Entities[1], schema.Entities[0]
			schema.Relations[1], schema.Relations[2] = schema.Relations[2], schema.Relations[1]
		}
		if err := schema.AccumulateInheritance(); err != nil {
			t.Fatal(err)
		}
		r := newRenderer(schema, DefaultConfig())
		index := buildRolePlayerIndex(schema, r.cfg.SkipAbstract)
		registry := BuildRegistryData(schema, RegistryConfig{SkipAbstract: true})
		for i, want := range []string{"person", "contract"} {
			role := registry.RelationSchema[0].Roles[i]
			key := roleLookupKey{"assignment", role.RoleName}
			if got := r.findPlays(key); got != want || index[key] != want || !reflect.DeepEqual(role.PlayerTypes, []string{want}) {
				t.Errorf("childFirst=%t, role %s: scan=%q index=%q registry=%v, want %q", childFirst, key.role, got, index[key], role.PlayerTypes, want)
			}
		}
	}
}

func TestDeclaredRolePlayersPrecedeInheritedPlayers(t *testing.T) {
	holder := []PlaysSpec{{Relation: "assignment", Role: "holder"}}
	source := []PlaysSpec{{Relation: "assignment", Role: "source"}}
	for _, explicit := range []bool{false, true} {
		schema := &ParsedSchema{
			Entities:  []EntitySpec{{Name: "student", Parent: "person"}},
			Relations: []RelationSpec{{Name: "sale", Parent: "contract"}},
		}
		if explicit {
			schema.Entities = append(schema.Entities, EntitySpec{Name: "company", Plays: holder})
			schema.Relations = append(schema.Relations, RelationSpec{Name: "lease", Plays: source})
		}
		schema.Entities = append(schema.Entities, EntitySpec{Name: "person", Abstract: true, Plays: holder})
		schema.Relations = append(schema.Relations, RelationSpec{Name: "contract", Abstract: true, Plays: source})
		if err := schema.AccumulateInheritance(); err != nil {
			t.Fatal(err)
		}
		for _, skip := range []bool{false, true} {
			wantHolder, wantSource := "person", "contract"
			if explicit {
				wantHolder, wantSource = "company", "lease"
			} else if skip {
				wantHolder, wantSource = "student", "sale"
			}
			r := newRenderer(schema, RenderConfig{SkipAbstract: skip})
			index := buildRolePlayerIndex(schema, skip)
			for role, want := range map[string]string{"holder": wantHolder, "source": wantSource} {
				key := roleLookupKey{"assignment", role}
				if got := r.findPlays(key); got != want || index[key] != want {
					t.Errorf("skip=%t explicit=%t %s: scan=%q index=%q, want %q", skip, explicit, role, got, index[key], want)
				}
			}
		}
	}
}

func TestExplicitPlayerRedeclaresAbstractRole(t *testing.T) {
	schema, err := ParseSchema(`define entity student sub actor, plays assignment:holder @card(0..1);
entity company, plays assignment:holder; entity actor @abstract, plays assignment:holder;
relation assignment, relates holder;`)
	if err != nil {
		t.Fatal(err)
	}
	key := roleLookupKey{"assignment", "holder"}
	for _, inherit := range []bool{false, true} {
		if inherit {
			if err := schema.AccumulateInheritance(); err != nil {
				t.Fatal(err)
			}
		}
		for _, skip := range []bool{false, true} {
			r := newRenderer(schema, RenderConfig{SkipAbstract: skip})
			got := r.findPlays(key)
			indexed := buildRolePlayerIndex(schema, skip)[key]
			if got != "student" || indexed != got {
				t.Fatalf("inherit=%v skip=%v: scan=%q index=%q", inherit, skip, got, indexed)
			}
		}
	}
}
