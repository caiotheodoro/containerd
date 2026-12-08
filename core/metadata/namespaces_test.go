/*
   Copyright The containerd Authors.

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package metadata

import (
	"context"
	"testing"

	"github.com/containerd/containerd/v2/core/containers"
	"github.com/containerd/containerd/v2/core/content"
	"github.com/containerd/containerd/v2/core/leases"
	api "github.com/containerd/containerd/v2/core/sandbox"
	"github.com/containerd/containerd/v2/pkg/namespaces"
	"github.com/containerd/containerd/v2/pkg/protobuf/types"
	"github.com/containerd/errdefs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func TestCreateDelete(t *testing.T) {
	ctx, db := testDB(t)

	subtests := []struct {
		name     string
		create   func(t *testing.T, ctx context.Context)
		validate func(t *testing.T, err error)
	}{
		{
			name:   "empty",
			create: func(t *testing.T, ctx context.Context) {},
			validate: func(t *testing.T, err error) {
				require.NoError(t, err)
			},
		},
		{
			name: "not-empty",
			create: func(t *testing.T, ctx context.Context) {
				store := NewContainerStore(db)
				_, err := store.Create(ctx, containers.Container{
					ID:      "c1",
					Runtime: containers.RuntimeInfo{Name: "rt"},
					Spec:    &types.Any{},
				})
				require.NoError(t, err)

				db.Update(func(tx *bbolt.Tx) error {
					ns, err := namespaces.NamespaceRequired(ctx)
					if err != nil {
						return err
					}
					bucket, err := createSnapshotterBucket(tx, ns, "testss")
					if err != nil {
						return err
					}
					return bucket.Put([]byte("key"), []byte("value"))
				})
			},
			validate: func(t *testing.T, err error) {
				require.Error(t, err)
				assert.Contains(t, err.Error(), `still has containers, snapshots on "testss" snapshotter`)
			},
		},
	}

	for _, subtest := range subtests {
		ns := subtest.name
		ctx = namespaces.WithNamespace(ctx, ns)

		t.Run(subtest.name, func(t *testing.T) {
			err := db.Update(func(tx *bbolt.Tx) error {
				store := NewNamespaceStore(tx)
				return store.Create(ctx, ns, nil)
			})
			require.NoError(t, err)

			subtest.create(t, ctx)

			err = db.Update(func(tx *bbolt.Tx) error {
				store := NewNamespaceStore(tx)
				return store.Delete(ctx, ns)
			})
			subtest.validate(t, err)
		})
	}
}

func TestDeleteNamespaceWithObjects(t *testing.T) {
	ctx, db := testDB(t)

	testcases := []struct {
		name       string
		objectType string
		create     func(t *testing.T, ctx context.Context)
		cleanup    func(t *testing.T, ctx context.Context)
	}{
		{
			name:       "ingest",
			objectType: "ingests",
			create: func(t *testing.T, ctx context.Context) {
				w, err := db.ContentStore().Writer(ctx, content.WithRef("test-ingest"))
				require.NoError(t, err)
				require.NoError(t, w.Close())
			},
			cleanup: func(t *testing.T, ctx context.Context) {
				require.NoError(t, db.ContentStore().Abort(ctx, "test-ingest"))
			},
		},
		{
			name:       "sandbox",
			objectType: "sandboxes",
			create: func(t *testing.T, ctx context.Context) {
				_, err := NewSandboxStore(db).Create(ctx, api.Sandbox{
					ID:        "test-sandbox",
					Spec:      &types.Any{TypeUrl: "test", Value: []byte{1}},
					Runtime:   api.RuntimeOpts{Name: "test-runtime"},
					Sandboxer: "test-sandboxer",
				})
				require.NoError(t, err)
			},
			cleanup: func(t *testing.T, ctx context.Context) {
				require.NoError(t, NewSandboxStore(db).Delete(ctx, "test-sandbox"))
			},
		},
		{
			name:       "lease",
			objectType: "leases",
			create: func(t *testing.T, ctx context.Context) {
				_, err := NewLeaseManager(db).Create(ctx, leases.WithID("test-lease"))
				require.NoError(t, err)
			},
			cleanup: func(t *testing.T, ctx context.Context) {
				require.NoError(t, NewLeaseManager(db).Delete(ctx, leases.Lease{ID: "test-lease"}))
			},
		},
	}

	for _, testcase := range testcases {
		t.Run(testcase.name, func(t *testing.T) {
			ns := "test-delete-" + testcase.name
			nsctx := namespaces.WithNamespace(ctx, ns)

			err := db.Update(func(tx *bbolt.Tx) error {
				return NewNamespaceStore(tx).Create(nsctx, ns, nil)
			})
			require.NoError(t, err)

			testcase.create(t, nsctx)

			err = db.Update(func(tx *bbolt.Tx) error {
				return NewNamespaceStore(tx).Delete(nsctx, ns)
			})
			require.Error(t, err)
			assert.ErrorIs(t, err, errdefs.ErrFailedPrecondition)
			assert.Contains(t, err.Error(), testcase.objectType)

			testcase.cleanup(t, nsctx)

			err = db.Update(func(tx *bbolt.Tx) error {
				return NewNamespaceStore(tx).Delete(nsctx, ns)
			})
			require.NoError(t, err)
		})
	}
}
