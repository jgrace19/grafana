package seeding

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/grafana/pkg/infra/log"
	"github.com/grafana/grafana/pkg/services/accesscontrol"
	"github.com/grafana/grafana/pkg/services/org"
	"github.com/grafana/grafana/pkg/services/pluginsintegration/pluginaccesscontrol"
)

type fakeRoleStore struct {
	roles            map[string]*accesscontrol.RoleDTO
	loadErr          error
	setRoleErr       error
	setPermsErr      error
	createRoleErr    error
	deleteRolesErr   error
	createdRoles     []accesscontrol.RoleDTO
	updatedRoles     []accesscontrol.RoleDTO
	updatedPerms     []accesscontrol.RoleDTO
	deletedRoleUIDs  []string
	deleteRolesCalls int
}

func (f *fakeRoleStore) LoadRoles(_ context.Context) (map[string]*accesscontrol.RoleDTO, error) {
	if f.loadErr != nil {
		return nil, f.loadErr
	}
	return f.roles, nil
}

func (f *fakeRoleStore) SetRole(_ context.Context, _ *accesscontrol.RoleDTO, wantedRole accesscontrol.RoleDTO) error {
	if f.setRoleErr != nil {
		return f.setRoleErr
	}
	f.updatedRoles = append(f.updatedRoles, wantedRole)
	return nil
}

func (f *fakeRoleStore) SetPermissions(_ context.Context, _ *accesscontrol.RoleDTO, wantedRole accesscontrol.RoleDTO) error {
	if f.setPermsErr != nil {
		return f.setPermsErr
	}
	f.updatedPerms = append(f.updatedPerms, wantedRole)
	return nil
}

func (f *fakeRoleStore) CreateRole(_ context.Context, role accesscontrol.RoleDTO) error {
	if f.createRoleErr != nil {
		return f.createRoleErr
	}
	f.createdRoles = append(f.createdRoles, role)
	return nil
}

func (f *fakeRoleStore) DeleteRoles(_ context.Context, roleUIDs []string) error {
	f.deleteRolesCalls++
	if f.deleteRolesErr != nil {
		return f.deleteRolesErr
	}
	f.deletedRoleUIDs = append(f.deletedRoleUIDs, roleUIDs...)
	return nil
}

type fakeSeedingBackend struct {
	previous   map[accesscontrol.SeedPermission]struct{}
	loadErr    error
	applyErr   error
	added      []accesscontrol.SeedPermission
	removed    []accesscontrol.SeedPermission
	updated    map[accesscontrol.SeedPermission]accesscontrol.SeedPermission
	applyCalls int
}

func (b *fakeSeedingBackend) LoadPrevious(_ context.Context) (map[accesscontrol.SeedPermission]struct{}, error) {
	if b.loadErr != nil {
		return nil, b.loadErr
	}
	out := make(map[accesscontrol.SeedPermission]struct{}, len(b.previous))
	for k, v := range b.previous {
		out[k] = v
	}
	return out, nil
}

func (b *fakeSeedingBackend) Apply(
	_ context.Context,
	added, removed []accesscontrol.SeedPermission,
	updated map[accesscontrol.SeedPermission]accesscontrol.SeedPermission,
) error {
	b.applyCalls++
	b.added = added
	b.removed = removed
	b.updated = updated
	return b.applyErr
}

func TestSeeder_SetDesiredPermissionsAndSeededFlag(t *testing.T) {
	s := New(log.NewNopLogger(), &fakeRoleStore{}, &fakeSeedingBackend{})
	assert.False(t, s.HasSeededAlready())

	s.MarkSeededAlready()
	assert.True(t, s.HasSeededAlready())

	perm := accesscontrol.SeedPermission{BuiltInRole: string(org.RoleViewer), Action: "dashboards:read", Scope: "dashboards:*"}
	s.SetDesiredPermissions(map[accesscontrol.SeedPermission]struct{}{perm: {}})
	assert.Contains(t, s.builtinsPermissions, perm)

	s.SetDesiredPermissions(nil)
	assert.NotNil(t, s.builtinsPermissions)
	assert.Empty(t, s.builtinsPermissions)
}

func TestSeeder_Seed(t *testing.T) {
	ctx := context.Background()

	t.Run("diffs added, removed, and updated scopes while preserving unregistered and legacy plugin permissions", func(t *testing.T) {
		unchanged := accesscontrol.SeedPermission{BuiltInRole: "Viewer", Action: "dashboards:read", Scope: "dashboards:*"}
		removedCore := accesscontrol.SeedPermission{BuiltInRole: "Viewer", Action: "folders:read", Scope: "folders:*"}
		updatedOld := accesscontrol.SeedPermission{BuiltInRole: "Editor", Action: "datasources:read", Scope: "datasources:id:1"}
		updatedNew := accesscontrol.SeedPermission{BuiltInRole: "Editor", Action: "datasources:read", Scope: "datasources:*"}
		addedCore := accesscontrol.SeedPermission{BuiltInRole: "Admin", Action: "users:read", Scope: "users:*"}

		legacyPluginAccess := accesscontrol.SeedPermission{
			BuiltInRole: "Viewer",
			Action:      pluginaccesscontrol.ActionAppAccess,
			Scope:       "plugins:id:my-plugin",
			Origin:      "my-plugin",
		}
		unregisteredPluginPerm := accesscontrol.SeedPermission{
			BuiltInRole: "Viewer",
			Action:      "other-plugin:read",
			Scope:       "other-plugin:*",
			Origin:      "other-plugin",
		}
		registeredPluginRemoved := accesscontrol.SeedPermission{
			BuiltInRole: "Viewer",
			Action:      "my-plugin:old",
			Scope:       "my-plugin:*",
			Origin:      "my-plugin",
		}
		// Non-wildcard ActionAppAccess without origin should also be preserved by backward-compat logic in permissionDiff.
		legacyNoOriginAppAccess := accesscontrol.SeedPermission{
			BuiltInRole: "Editor",
			Action:      pluginaccesscontrol.ActionAppAccess,
			Scope:       "plugins:id:legacy-app",
		}
		// Wildcard ActionAppAccess without origin should be removed when absent from desired.
		wildcardAppAccess := accesscontrol.SeedPermission{
			BuiltInRole: "Admin",
			Action:      pluginaccesscontrol.ActionAppAccess,
			Scope:       pluginaccesscontrol.ScopeProvider.GetResourceAllScope(),
		}

		backend := &fakeSeedingBackend{
			previous: map[accesscontrol.SeedPermission]struct{}{
				unchanged:               {},
				removedCore:             {},
				updatedOld:              {},
				legacyPluginAccess:      {},
				unregisteredPluginPerm:  {},
				registeredPluginRemoved: {},
				legacyNoOriginAppAccess: {},
				wildcardAppAccess:       {},
			},
		}

		s := New(log.NewNopLogger(), &fakeRoleStore{}, backend)
		s.seededPlugins["my-plugin"] = true
		s.SetDesiredPermissions(map[accesscontrol.SeedPermission]struct{}{
			unchanged:  {},
			updatedNew: {},
			addedCore:  {},
		})

		err := s.Seed(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, backend.applyCalls)
		assert.ElementsMatch(t, []accesscontrol.SeedPermission{addedCore}, backend.added)
		assert.ElementsMatch(t, []accesscontrol.SeedPermission{
			removedCore,
			updatedOld,
			registeredPluginRemoved,
			wildcardAppAccess,
		}, backend.removed)
		assert.Equal(t, map[accesscontrol.SeedPermission]accesscontrol.SeedPermission{
			updatedOld: updatedNew,
		}, backend.updated)
	})

	t.Run("propagates LoadPrevious error", func(t *testing.T) {
		backend := &fakeSeedingBackend{loadErr: errors.New("load failed")}
		s := New(log.NewNopLogger(), &fakeRoleStore{}, backend)

		err := s.Seed(ctx)
		require.EqualError(t, err, "load failed")
		assert.Zero(t, backend.applyCalls)
	})

	t.Run("propagates Apply error", func(t *testing.T) {
		backend := &fakeSeedingBackend{applyErr: errors.New("apply failed")}
		s := New(log.NewNopLogger(), &fakeRoleStore{}, backend)

		err := s.Seed(ctx)
		require.EqualError(t, err, "apply failed")
		assert.Equal(t, 1, backend.applyCalls)
	})
}

func TestSeeder_SeedRoles(t *testing.T) {
	ctx := context.Background()

	t.Run("creates missing roles, updates changed metadata and permissions, and skips unchanged roles", func(t *testing.T) {
		unchangedRole := accesscontrol.RoleDTO{
			UID:         "uid-unchanged",
			Name:        "fixed:dashboards:reader",
			DisplayName: "Dashboard Reader",
			Description: "Reads dashboards",
			Group:       "Dashboards",
			Permissions: []accesscontrol.Permission{{Action: "dashboards:read", Scope: "dashboards:*"}},
		}
		metaChangedExisting := &accesscontrol.RoleDTO{
			UID:         "uid-meta",
			Name:        "fixed:folders:reader",
			DisplayName: "Old Name",
			Description: "Old Desc",
			Group:       "Folders",
			Permissions: []accesscontrol.Permission{{Action: "folders:read", Scope: "folders:*"}},
		}
		metaChangedWanted := accesscontrol.RoleDTO{
			UID:         "uid-meta",
			Name:        "fixed:folders:reader",
			DisplayName: "New Name",
			Description: "Old Desc",
			Group:       "Folders",
			Permissions: []accesscontrol.Permission{{Action: "folders:read", Scope: "folders:*"}},
		}
		permsChangedExisting := &accesscontrol.RoleDTO{
			UID:         "uid-perms",
			Name:        "plugins:my-app:editor",
			DisplayName: "My App Editor",
			Group:       "My App",
			Permissions: []accesscontrol.Permission{{Action: "my-app:read", Scope: "my-app:*"}},
		}
		permsChangedWanted := accesscontrol.RoleDTO{
			UID:         "uid-perms",
			Name:        "plugins:my-app:editor",
			DisplayName: "My App Editor",
			Group:       "My App",
			Permissions: []accesscontrol.Permission{
				{Action: "my-app:read", Scope: "my-app:*"},
				{Action: "my-app:write", Scope: "my-app:*"},
			},
		}
		missingRole := accesscontrol.RoleDTO{
			UID:         "uid-new",
			Name:        "fixed:alerts:reader",
			DisplayName: "Alert Reader",
			Permissions: []accesscontrol.Permission{{Action: "alert.rules:read", Scope: "folders:*"}},
		}

		store := &fakeRoleStore{
			roles: map[string]*accesscontrol.RoleDTO{
				unchangedRole.Name:        &unchangedRole,
				metaChangedExisting.Name:  metaChangedExisting,
				permsChangedExisting.Name: permsChangedExisting,
			},
		}

		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})
		err := s.SeedRoles(ctx, []accesscontrol.RoleRegistration{
			{Role: unchangedRole, Grants: []string{string(org.RoleViewer)}},
			{Role: metaChangedWanted, Grants: []string{string(org.RoleEditor)}, Exclude: []string{string(org.RoleAdmin)}},
			{Role: permsChangedWanted, Grants: []string{string(org.RoleEditor)}},
			{Role: missingRole, Grants: []string{accesscontrol.RoleGrafanaAdmin}},
		})
		require.NoError(t, err)

		assert.Equal(t, []accesscontrol.RoleDTO{missingRole}, store.createdRoles)
		assert.Equal(t, []accesscontrol.RoleDTO{metaChangedWanted}, store.updatedRoles)
		assert.Equal(t, []accesscontrol.RoleDTO{permsChangedWanted}, store.updatedPerms)

		assert.True(t, s.seededFixedRoles[unchangedRole.Name])
		assert.True(t, s.seededFixedRoles[metaChangedWanted.Name])
		assert.True(t, s.seededFixedRoles[missingRole.Name])
		assert.True(t, s.seededPluginRoles[permsChangedWanted.Name])
		assert.True(t, s.seededPlugins["my-app"])

		// Verify parent role expansion and Exclude behavior.
		assert.Contains(t, s.builtinsPermissions, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleAdmin), Action: "dashboards:read", Scope: "dashboards:*",
		})
		assert.Contains(t, s.builtinsPermissions, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleEditor), Action: "folders:read", Scope: "folders:*",
		})
		assert.NotContains(t, s.builtinsPermissions, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleAdmin), Action: "folders:read", Scope: "folders:*",
		})
		assert.Contains(t, s.builtinsPermissions, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleEditor), Action: "my-app:write", Scope: "my-app:*", Origin: "my-app",
		})
		assert.Contains(t, s.builtinsPermissions, accesscontrol.SeedPermission{
			BuiltInRole: accesscontrol.RoleGrafanaAdmin, Action: "alert.rules:read", Scope: "folders:*",
		})
	})

	t.Run("propagates LoadRoles error", func(t *testing.T) {
		store := &fakeRoleStore{loadErr: errors.New("load roles failed")}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})
		err := s.SeedRoles(ctx, nil)
		require.EqualError(t, err, "load roles failed")
	})

	t.Run("propagates SetRole error", func(t *testing.T) {
		existing := &accesscontrol.RoleDTO{Name: "fixed:r1", DisplayName: "Old"}
		store := &fakeRoleStore{
			roles:      map[string]*accesscontrol.RoleDTO{"fixed:r1": existing},
			setRoleErr: errors.New("set role failed"),
		}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})
		err := s.SeedRoles(ctx, []accesscontrol.RoleRegistration{
			{Role: accesscontrol.RoleDTO{Name: "fixed:r1", DisplayName: "New"}},
		})
		require.EqualError(t, err, "set role failed")
	})

	t.Run("propagates SetPermissions error", func(t *testing.T) {
		existing := &accesscontrol.RoleDTO{Name: "fixed:r1"}
		store := &fakeRoleStore{
			roles:       map[string]*accesscontrol.RoleDTO{"fixed:r1": existing},
			setPermsErr: errors.New("set perms failed"),
		}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})
		err := s.SeedRoles(ctx, []accesscontrol.RoleRegistration{
			{Role: accesscontrol.RoleDTO{
				Name:        "fixed:r1",
				Permissions: []accesscontrol.Permission{{Action: "a:b"}},
			}},
		})
		require.EqualError(t, err, "set perms failed")
	})

	t.Run("propagates CreateRole error", func(t *testing.T) {
		store := &fakeRoleStore{
			roles:         map[string]*accesscontrol.RoleDTO{},
			createRoleErr: errors.New("create role failed"),
		}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})
		err := s.SeedRoles(ctx, []accesscontrol.RoleRegistration{
			{Role: accesscontrol.RoleDTO{Name: "fixed:new"}},
		})
		require.EqualError(t, err, "create role failed")
	})
}

func TestNeedsRoleAndPermissionsUpdate(t *testing.T) {
	t.Run("needsRoleUpdate", func(t *testing.T) {
		base := &accesscontrol.RoleDTO{
			Name:        "fixed:test",
			DisplayName: "Display",
			Description: "Desc",
			Group:       "Group",
			Hidden:      false,
		}
		assert.True(t, needsRoleUpdate(nil, *base))
		assert.False(t, needsRoleUpdate(base, *base))
		assert.False(t, needsRoleUpdate(base, accesscontrol.RoleDTO{Name: "fixed:other", DisplayName: "Changed"}))

		changedDisplay := *base
		changedDisplay.DisplayName = "New Display"
		assert.True(t, needsRoleUpdate(base, changedDisplay))

		changedDesc := *base
		changedDesc.Description = "New Desc"
		assert.True(t, needsRoleUpdate(base, changedDesc))

		changedGroup := *base
		changedGroup.Group = "New Group"
		assert.True(t, needsRoleUpdate(base, changedGroup))

		changedHidden := *base
		changedHidden.Hidden = true
		assert.True(t, needsRoleUpdate(base, changedHidden))
	})

	t.Run("needsPermissionsUpdate", func(t *testing.T) {
		existing := &accesscontrol.RoleDTO{
			Permissions: []accesscontrol.Permission{
				{Action: "a:read", Scope: "a:*"},
				{Action: "a:write", Scope: "a:*"},
			},
		}
		assert.True(t, needsPermissionsUpdate(nil, *existing))
		// Order-insensitive match.
		assert.False(t, needsPermissionsUpdate(existing, accesscontrol.RoleDTO{
			Permissions: []accesscontrol.Permission{
				{Action: "a:write", Scope: "a:*"},
				{Action: "a:read", Scope: "a:*"},
			},
		}))
		// Different length.
		assert.True(t, needsPermissionsUpdate(existing, accesscontrol.RoleDTO{
			Permissions: []accesscontrol.Permission{{Action: "a:read", Scope: "a:*"}},
		}))
		// Same length, different scope.
		assert.True(t, needsPermissionsUpdate(existing, accesscontrol.RoleDTO{
			Permissions: []accesscontrol.Permission{
				{Action: "a:read", Scope: "a:id:1"},
				{Action: "a:write", Scope: "a:*"},
			},
		}))
	})
}

func TestSeeder_SeedRole(t *testing.T) {
	ctx := context.Background()

	t.Run("creates new plugin role with deduplicated permissions", func(t *testing.T) {
		store := &fakeRoleStore{roles: map[string]*accesscontrol.RoleDTO{}}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})

		role := accesscontrol.RoleDTO{
			OrgID:       99, // Should be forced to GlobalOrgID.
			Version:     1,
			UID:         "uid-1",
			Name:        "plugins:test-app:reader",
			DisplayName: "Test App Reader",
			Permissions: []accesscontrol.Permission{
				{Action: "test-app:read", Scope: "test-app:*"},
				{Action: "test-app:read", Scope: "test-app:*"},
				{Action: "test-app:list", Scope: ""},
			},
		}

		err := s.SeedRole(ctx, role, []string{string(org.RoleViewer)})
		require.NoError(t, err)
		require.Len(t, store.createdRoles, 1)
		assert.Equal(t, int64(accesscontrol.GlobalOrgID), store.createdRoles[0].OrgID)
		assert.Len(t, store.createdRoles[0].Permissions, 2)
		assert.True(t, s.seededPluginRoles[role.Name])
		assert.True(t, s.seededPlugins["test-app"])
		assert.Contains(t, s.builtinsPermissions, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleViewer),
			Action:      "test-app:read",
			Scope:       "test-app:*",
			Origin:      "test-app",
		})
	})

	t.Run("updates existing fixed role metadata and permissions", func(t *testing.T) {
		existing := &accesscontrol.RoleDTO{
			Name:        "fixed:test:reader",
			DisplayName: "Old",
			Permissions: []accesscontrol.Permission{{Action: "test:old"}},
		}
		store := &fakeRoleStore{
			roles: map[string]*accesscontrol.RoleDTO{existing.Name: existing},
		}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})

		err := s.SeedRole(ctx, accesscontrol.RoleDTO{
			Name:        "fixed:test:reader",
			DisplayName: "New",
			Permissions: []accesscontrol.Permission{{Action: "test:new"}},
		}, []string{string(org.RoleAdmin)})
		require.NoError(t, err)
		assert.Len(t, store.updatedRoles, 1)
		assert.Len(t, store.updatedPerms, 1)
		assert.True(t, s.seededFixedRoles["fixed:test:reader"])
	})

	t.Run("propagates store errors", func(t *testing.T) {
		s := New(log.NewNopLogger(), &fakeRoleStore{loadErr: errors.New("load err")}, &fakeSeedingBackend{})
		require.EqualError(t, s.SeedRole(ctx, accesscontrol.RoleDTO{Name: "fixed:a"}, nil), "load err")

		s = New(log.NewNopLogger(), &fakeRoleStore{roles: map[string]*accesscontrol.RoleDTO{}, createRoleErr: errors.New("create err")}, &fakeSeedingBackend{})
		require.EqualError(t, s.SeedRole(ctx, accesscontrol.RoleDTO{Name: "fixed:a"}, nil), "create err")

		existing := &accesscontrol.RoleDTO{Name: "fixed:a", DisplayName: "Old"}
		s = New(log.NewNopLogger(), &fakeRoleStore{roles: map[string]*accesscontrol.RoleDTO{"fixed:a": existing}, setRoleErr: errors.New("set role err")}, &fakeSeedingBackend{})
		require.EqualError(t, s.SeedRole(ctx, accesscontrol.RoleDTO{Name: "fixed:a", DisplayName: "New"}, nil), "set role err")

		s = New(log.NewNopLogger(), &fakeRoleStore{roles: map[string]*accesscontrol.RoleDTO{"fixed:a": existing}, setPermsErr: errors.New("set perms err")}, &fakeSeedingBackend{})
		require.EqualError(t, s.SeedRole(ctx, accesscontrol.RoleDTO{Name: "fixed:a", DisplayName: "Old", Permissions: []accesscontrol.Permission{{Action: "x:y"}}}, nil), "set perms err")
	})
}

func TestAppendDesiredPermissions(t *testing.T) {
	t.Run("handles nil arguments safely", func(t *testing.T) {
		AppendDesiredPermissions(nil, log.NewNopLogger(), &accesscontrol.RoleDTO{}, []string{"Viewer"}, nil)
		out := map[accesscontrol.SeedPermission]struct{}{}
		AppendDesiredPermissions(out, log.NewNopLogger(), nil, []string{"Viewer"}, nil)
		assert.Empty(t, out)
	})

	t.Run("ignores ActionAppAccess for plugin roles and sets Origin", func(t *testing.T) {
		out := map[accesscontrol.SeedPermission]struct{}{}
		role := &accesscontrol.RoleDTO{
			Name: "plugins:sample-app:viewer",
			Permissions: []accesscontrol.Permission{
				{Action: pluginaccesscontrol.ActionAppAccess, Scope: "plugins:id:sample-app"},
				{Action: "sample-app:read", Scope: "sample-app:*"},
			},
		}

		AppendDesiredPermissions(out, log.NewNopLogger(), role, []string{string(org.RoleViewer)}, []string{string(org.RoleEditor)})

		// Viewer expands to Viewer, Editor, Admin; Editor is excluded.
		assert.Contains(t, out, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleViewer), Action: "sample-app:read", Scope: "sample-app:*", Origin: "sample-app",
		})
		assert.Contains(t, out, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleAdmin), Action: "sample-app:read", Scope: "sample-app:*", Origin: "sample-app",
		})
		assert.NotContains(t, out, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleEditor), Action: "sample-app:read", Scope: "sample-app:*", Origin: "sample-app",
		})
		assert.NotContains(t, out, accesscontrol.SeedPermission{
			BuiltInRole: string(org.RoleViewer), Action: pluginaccesscontrol.ActionAppAccess, Scope: "plugins:id:sample-app", Origin: "sample-app",
		})
	})
}

func TestSeeder_ClearPluginPermissionsAndRoles(t *testing.T) {
	s := New(log.NewNopLogger(), &fakeRoleStore{}, &fakeSeedingBackend{})

	pActionColon := accesscontrol.SeedPermission{BuiltInRole: "Viewer", Action: "my-app:read", Scope: "", Origin: "my-app"}
	pActionDot := accesscontrol.SeedPermission{BuiltInRole: "Viewer", Action: "my-app.items:read", Scope: "", Origin: "my-app"}
	pScopeSuffix := accesscontrol.SeedPermission{BuiltInRole: "Viewer", Action: "plugins:write", Scope: "plugins:id:my-app", Origin: "my-app"}
	pNonMatchingSameOrigin := accesscontrol.SeedPermission{BuiltInRole: "Viewer", Action: "unrelated:read", Scope: "other:id:xyz", Origin: "my-app"}
	pOtherPlugin := accesscontrol.SeedPermission{BuiltInRole: "Viewer", Action: "other-app:read", Scope: "plugins:id:other-app", Origin: "other-app"}

	s.SetDesiredPermissions(map[accesscontrol.SeedPermission]struct{}{
		pActionColon:           {},
		pActionDot:             {},
		pScopeSuffix:           {},
		pNonMatchingSameOrigin: {},
		pOtherPlugin:           {},
	})

	s.ClearBasicRolesPluginPermissions("my-app")

	assert.NotContains(t, s.builtinsPermissions, pActionColon)
	assert.NotContains(t, s.builtinsPermissions, pActionDot)
	assert.NotContains(t, s.builtinsPermissions, pScopeSuffix)
	assert.Contains(t, s.builtinsPermissions, pNonMatchingSameOrigin)
	assert.Contains(t, s.builtinsPermissions, pOtherPlugin)

	s.seededPluginRoles["plugins:my-app:reader"] = true
	s.seededPluginRoles["plugins:my-app:editor"] = true
	s.seededPluginRoles["plugins:other-app:reader"] = true

	s.ClearPluginRoles("my-app")

	assert.NotContains(t, s.seededPluginRoles, "plugins:my-app:reader")
	assert.NotContains(t, s.seededPluginRoles, "plugins:my-app:editor")
	assert.Contains(t, s.seededPluginRoles, "plugins:other-app:reader")
}

func TestRolesToUpgrade(t *testing.T) {
	assert.Empty(t, RolesToUpgrade(nil, nil))

	roles := RolesToUpgrade(
		[]accesscontrol.SeedPermission{
			{BuiltInRole: "Viewer", Action: "a"},
			{BuiltInRole: "Editor", Action: "b"},
			{BuiltInRole: "Viewer", Action: "c"},
		},
		[]accesscontrol.SeedPermission{
			{BuiltInRole: "Editor", Action: "d"},
			{BuiltInRole: "Admin", Action: "e"},
		},
	)
	assert.ElementsMatch(t, []string{"Viewer", "Editor", "Admin"}, roles)
}

func TestSeeder_RemoveAbsentRoles(t *testing.T) {
	ctx := context.Background()

	t.Run("removes unseeded fixed roles and unseeded roles for registered plugins only", func(t *testing.T) {
		store := &fakeRoleStore{
			roles: map[string]*accesscontrol.RoleDTO{
				"nil-entry":                   nil,
				"fixed:active":                {UID: "uid-fixed-active", Name: "fixed:active"},
				"fixed:obsolete":              {UID: "uid-fixed-obsolete", Name: "fixed:obsolete"},
				"plugins:loaded-app:active":   {UID: "uid-plugin-active", Name: "plugins:loaded-app:active"},
				"plugins:loaded-app:obsolete": {UID: "uid-plugin-obsolete", Name: "plugins:loaded-app:obsolete"},
				"plugins:failed-app:kept":     {UID: "uid-plugin-failed", Name: "plugins:failed-app:kept"},
				"custom:user-role":            {UID: "uid-custom", Name: "custom:user-role"},
			},
		}

		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})
		s.seededFixedRoles["fixed:active"] = true
		s.seededPlugins["loaded-app"] = true
		s.seededPluginRoles["plugins:loaded-app:active"] = true

		err := s.RemoveAbsentRoles(ctx)
		require.NoError(t, err)
		assert.Equal(t, 1, store.deleteRolesCalls)
		assert.ElementsMatch(t, []string{"uid-fixed-obsolete", "uid-plugin-obsolete"}, store.deletedRoleUIDs)
	})

	t.Run("propagates LoadRoles error", func(t *testing.T) {
		store := &fakeRoleStore{loadErr: errors.New("load failed")}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})

		err := s.RemoveAbsentRoles(ctx)
		require.EqualError(t, err, "load failed")
		assert.Zero(t, store.deleteRolesCalls)
	})

	t.Run("propagates DeleteRoles error", func(t *testing.T) {
		store := &fakeRoleStore{
			roles:          map[string]*accesscontrol.RoleDTO{"fixed:stale": {UID: "uid-stale", Name: "fixed:stale"}},
			deleteRolesErr: errors.New("delete failed"),
		}
		s := New(log.NewNopLogger(), store, &fakeSeedingBackend{})

		err := s.RemoveAbsentRoles(ctx)
		require.EqualError(t, err, "delete failed")
	})
}
