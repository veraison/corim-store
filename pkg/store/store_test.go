package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
	"github.com/veraison/corim-store/pkg/model"
	"github.com/veraison/corim-store/pkg/util"
	"github.com/veraison/corim/comid"
	"github.com/veraison/corim/corim"
)

func TestStore_roundtrip(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	classIDBytes := comid.MustHexDecode(t,
		"7f454c4602010100000000000000000003003e00010000005058000000000000")
	implID, err := comid.NewBytesClassID(classIDBytes)
	require.NoError(t, err)
	platRefLookup := comid.Environment{Class: &comid.Class{ClassID: implID}}

	valueQuery := NewValueTripleQuery().Label("cca")
	assert.NoError(t, valueQuery.EnvironmentSubquery().UpdateFromCoRIM(&platRefLookup))

	valueTriples, err := store.QueryValueTriples(valueQuery)
	assert.NoError(t, err)
	assert.Len(t, valueTriples, 1)

	instanceIDBytes := comid.MustHexDecode(t,
		"0107060504030201000f0e0d0c0b0a090817161514131211101f1e1d1c1b1a1918")
	taLookup := comid.Environment{Instance: comid.MustNewUEIDInstance(instanceIDBytes)}

	keyQuery := NewKeyTripleQuery().Label("cca")
	assert.NoError(t, keyQuery.EnvironmentSubquery().UpdateFromCoRIM(&taLookup))

	keyTriples, err := store.QueryKeyTriples(keyQuery)
	assert.NoError(t, err)
	assert.Len(t, keyTriples, 1)
}

func TestStore_Open(t *testing.T) {
	testCases := []struct {
		title string
		cfg   *Config
		err   string
	}{
		{
			title: "ok",
			cfg:   NewConfig("sqlite", "file::memory:?cache=shared"),
		},
		{
			title: "bad DSN",
			cfg:   NewConfig("mysql", "foo"),
			err:   "invalid DSN: missing the slash separating the database name",
		},
		{
			title: "nil config",
			err:   "nil config",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.title, func(t *testing.T) {
			_, err := Open(context.Background(), tc.cfg)

			if tc.err == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.err)
			}
		})
	}
}

func TestStore_initialization(t *testing.T) {
	testStore, err := Open(context.Background(), NewConfig("sqlite", "file::memory:?cache=shared"))
	require.NoError(t, err)

	_, err = testStore.DB.(*bun.DB).DB.Exec("select * from measurements")
	assert.ErrorContains(t, err, "no such table")

	err = testStore.Init()
	require.NoError(t, err)

	err = testStore.Migrate()
	require.NoError(t, err)

	_, err = testStore.DB.(*bun.DB).DB.Exec("select * from measurements")
	assert.NoError(t, err)
}

func TestStore_AddBytes(t *testing.T) {
	testCases := []struct {
		title    string
		path     string
		bytes    []byte
		opts     []ConfigOption
		label    string
		activate bool
		err      string
	}{
		{
			title: "ok unsigned/no label/no activate",
			path:  "../../sample/corim/unsigned-cca-ta.cbor",
		},
		{
			title:    "ok unsigned/label/activate",
			path:     "../../sample/corim/unsigned-cca-ta.cbor",
			label:    "foo",
			activate: true,
		},
		{
			title: "ok signed",
			path:  "../../sample/corim/signed-cca-ta.cose",
			opts:  []ConfigOption{OptionInsecure},
		},
		{
			title: "nok signed without insecure",
			path:  "../../sample/corim/signed-cca-ta.cose",
			err:   "CoRIM signature must be verified",
		},
		{
			title: "nok input too short",
			bytes: []byte{0x01, 0x02},
			err:   "input too short",
		},
		{
			title: "nok unrecognized input format",
			bytes: []byte{0x01, 0x02, 0x03, 0x04},
			err:   "unrecognized input format",
		},
		{
			title: "nok bad unsigned",
			bytes: []byte{0xd9, 0x01, 0xf5, 0x01},
			err:   "cannot unmarshal positive integer into Go value of type struct",
		},
		{
			title: "nok bad signed",
			bytes: []byte{0xd2, 0x01, 0x02, 0x03},
			opts:  []ConfigOption{OptionInsecure},
			err:   "failed CBOR decoding for COSE-Sign1",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.title, func(t *testing.T) {
			var err error
			var bytes []byte

			if tc.path != "" {
				bytes, err = os.ReadFile(tc.path)
			} else {
				bytes = tc.bytes
			}
			require.NoError(t, err)

			cfg := NewConfig("sqlite", "file::memory:", tc.opts...)
			store, err := Open(context.Background(), cfg)
			require.NoError(t, err)
			require.NoError(t, store.Init())
			require.NoError(t, store.Migrate())

			err = store.AddBytes(bytes, tc.label, tc.activate)

			if tc.err == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.err)
			}

			require.NoError(t, store.Close())
		})
	}
}

func TestStore_Manifest_CRUD(t *testing.T) {
	bytes, err := os.ReadFile("../../sample/corim/unsigned-cca-ta.cbor")
	require.NoError(t, err)

	var unsigned corim.UnsignedCorim
	err = unsigned.FromCBOR(bytes)
	require.NoError(t, err)

	manifest, err := model.NewManifestFromCoRIM(&unsigned)
	require.NoError(t, err)
	manifest.Digest = []byte{0xde, 0xad, 0xbe, 0xef}
	manifest.Label = "label"
	manifest.SetActive(true)

	store, err := OpenWithDB(context.Background(), model.NewTestDB(t))
	require.NoError(t, err)

	err = store.AddManifest(manifest)
	assert.NoError(t, err)

	otherManifest, err := store.GetManifest(manifest.ManifestID, "label")
	assert.NoError(t, err)

	// note: we cannot simply compare ModuleTag's for equality be cause the
	// original is not going to have database-internal files (e.g. ID,
	// OwnerID, etc) set.

	modOrig := manifest.ModuleTags[0]
	modDB := otherManifest.ModuleTags[0]
	assert.Equal(t, modOrig.TagIDType, modDB.TagIDType)
	assert.Equal(t, modOrig.TagID, modDB.TagID)
	assert.Equal(t, modOrig.TagID, modDB.TagID)

	envOrig := modOrig.KeyTriples[0].Environment
	envDB := modDB.KeyTriples[0].Environment
	assert.Equal(t, envOrig.ClassType, envDB.ClassType)
	assert.Equal(t, envOrig.ClassBytes, envDB.ClassBytes)
	assert.Equal(t, envOrig.Vendor, envDB.Vendor)
	assert.Equal(t, envOrig.Model, envDB.Model)
	assert.Equal(t, envOrig.Layer, envDB.Layer)
	assert.Equal(t, envOrig.Index, envDB.Index)
	assert.Equal(t, envOrig.InstanceType, envDB.InstanceType)
	assert.Equal(t, envOrig.InstanceBytes, envDB.InstanceBytes)
	assert.Equal(t, envOrig.GroupType, envDB.GroupType)
	assert.Equal(t, envOrig.GroupBytes, envDB.GroupBytes)

	env, err := envOrig.ToCoRIM()
	require.NoError(t, err)

	_, err = store.GetActiveKeyTriples(env, "label", false)
	assert.NoError(t, err)

	_, err = store.GetActiveValueTriples(env, "label", false)
	assert.ErrorIs(t, err, ErrNoMatch)

	err = store.AddManifest(otherManifest)
	assert.ErrorContains(t, err, "already in store (digests match)")

	otherManifest.Digest = []byte{0x01, 0x02, 0x03, 0x04}
	err = store.AddManifest(otherManifest)
	assert.ErrorContains(t, err, "already in store but digests differ")

	store.cfg.Force = true
	err = store.AddManifest(otherManifest)
	assert.NoError(t, err)

	store.cfg.RequireLabel = true
	_, err = store.GetManifest(manifest.ManifestID, "")
	assert.ErrorContains(t, err, "a label must be specified")

	err = store.DeleteManifest(manifest.ManifestID, "label")
	assert.NoError(t, err)

	err = store.DeleteManifest(manifest.ManifestID, "label")
	assert.ErrorContains(t, err, "manifest with ID \"cca-ta\" not found")
}

// newForceTestStore returns a store with the '--force' flag that holds the manifest
// from sample/corim/unsigned-cca-ta.cbor, and a second manifest with the same
// ID, to be added over it.
func newForceTestStore(t *testing.T) (*Store, *model.Manifest) {
	bytes, err := os.ReadFile("../../sample/corim/unsigned-cca-ta.cbor")
	require.NoError(t, err)

	var unsigned corim.UnsignedCorim
	require.NoError(t, unsigned.FromCBOR(bytes))

	store, err := OpenWithDB(context.Background(), model.NewTestDB(t), OptionForce)
	require.NoError(t, err)

	original, err := model.NewManifestFromCoRIM(&unsigned)
	require.NoError(t, err)
	original.Label = "label"
	require.NoError(t, store.AddManifest(original))

	replacement, err := model.NewManifestFromCoRIM(&unsigned)
	require.NoError(t, err)
	replacement.Label = "label"

	return store, replacement
}

func TestStore_AddManifest_force_invalid_keeps_existing(t *testing.T) {
	store, replacement := newForceTestStore(t)

	// invalid: not-before is set but not-after is not
	notBefore := time.Now()
	replacement.NotBefore = &notBefore
	replacement.NotAfter = nil

	err := store.AddManifest(replacement)
	assert.ErrorContains(t, err, "not-before is set but not-after isn't")

	_, err = store.GetManifest(replacement.ManifestID, "label")
	assert.NoError(t, err, "existing manifest was deleted")
}

func TestStore_AddManifest_force_insert_error_keeps_existing(t *testing.T) {
	store, replacement := newForceTestStore(t)

	// the replacement is valid, but inserting it fails
	failManifestInserts(t, store)

	err := store.AddManifest(replacement)
	assert.ErrorContains(t, err, "insert failed")

	_, err = store.GetManifest(replacement.ManifestID, "label")
	assert.NoError(t, err, "existing manifest was deleted")
}

// failManifestInserts adds a trigger that makes every insert into the
// manifests table fail, and removes it when the test ends (the PostgreSQL and
// MariaDB test databases are shared between tests).
func failManifestInserts(t *testing.T, store *Store) {
	var create, drop []string

	switch store.DB.Dialect().Name() {
	case dialect.SQLite:
		create = []string{`CREATE TRIGGER fail_insert BEFORE INSERT ON manifests
			BEGIN SELECT RAISE(ABORT, 'insert failed'); END`}
		drop = []string{`DROP TRIGGER IF EXISTS fail_insert`}
	case dialect.PG:
		create = []string{
			`CREATE FUNCTION fail_insert() RETURNS trigger AS $$
			BEGIN RAISE EXCEPTION 'insert failed'; END $$ LANGUAGE plpgsql`,
			`CREATE TRIGGER fail_insert BEFORE INSERT ON manifests
			FOR EACH ROW EXECUTE FUNCTION fail_insert()`,
		}
		drop = []string{
			`DROP TRIGGER IF EXISTS fail_insert ON manifests`,
			`DROP FUNCTION IF EXISTS fail_insert()`,
		}
	case dialect.MySQL:
		create = []string{`CREATE TRIGGER fail_insert BEFORE INSERT ON manifests
			FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'insert failed'`}
		drop = []string{`DROP TRIGGER IF EXISTS fail_insert`}
	default:
		t.Skipf("unsupported dialect: %s", store.DB.Dialect().Name())
	}

	t.Cleanup(func() {
		for _, query := range drop {
			_, err := store.DB.ExecContext(context.Background(), query)
			assert.NoError(t, err)
		}
	})

	for _, query := range create {
		_, err := store.DB.ExecContext(store.Ctx, query)
		require.NoError(t, err)
	}
}

func TestStore_StringAggregatorExpr(t *testing.T) {
	testCases := []struct {
		title    string
		expected string
	}{
		{
			title:    "sqlite",
			expected: "GROUP_CONCAT(foo, ', ')",
		},
		{
			title:    "mysql",
			expected: "GROUP_CONCAT(foo SEPARATOR ', ')",
		},
		{
			title:    "pg",
			expected: "STRING_AGG(foo, ', ')",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.title, func(t *testing.T) {
			ret := StringAggregatorExprForDialect(tc.title, "foo")
			assert.Equal(t, tc.expected, ret)
		})
	}

	assert.Panics(t, func() { StringAggregatorExprForDialect("foo", "bar") })
}

func TestStore_ConcatExpr(t *testing.T) {
	testCases := []struct {
		title    string
		expected string
	}{
		{
			title:    "sqlite",
			expected: "foo || bar",
		},
		{
			title:    "mysql",
			expected: "CONCAT(foo, bar)",
		},
		{
			title:    "pg",
			expected: "foo || bar",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.title, func(t *testing.T) {
			ret := ConcatExprForDialect(tc.title, "foo", "bar")
			assert.Equal(t, tc.expected, ret)
		})
	}

	assert.Panics(t, func() { ConcatExprForDialect("foo", "bar", "qux") })
}

func TestStore_HexExpr(t *testing.T) {
	testCases := []struct {
		title    string
		expected string
	}{
		{
			title:    "sqlite",
			expected: "hex(foo)",
		},
		{
			title:    "mysql",
			expected: "hex(foo)",
		},
		{
			title:    "pg",
			expected: "encode(foo, 'hex')",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.title, func(t *testing.T) {
			ret := HexExprForDialect(tc.title, "foo")
			assert.Equal(t, tc.expected, ret)
		})
	}

	assert.Panics(t, func() { HexExprForDialect("foo", "bar") })
}

func TestStore_Digest(t *testing.T) {
	test_input := []byte{0xde, 0xad, 0xbe, 0xef}
	testCases := []struct {
		title    string
		expected []byte
	}{
		{
			title: "md5",
			expected: []byte{
				0x2f, 0x24, 0x92, 0x30, 0xa8, 0xe7, 0xc2, 0xbf,
				0x60, 0x05, 0xcc, 0xd2, 0x67, 0x92, 0x59, 0xec,
			},
		},
		{
			title: "sha256",
			expected: []byte{
				0x5f, 0x78, 0xc3, 0x32, 0x74, 0xe4, 0x3f, 0xa9,
				0xde, 0x56, 0x59, 0x26, 0x5c, 0x1d, 0x91, 0x7e,
				0x25, 0xc0, 0x37, 0x22, 0xdc, 0xb0, 0xb8, 0xd2,
				0x7d, 0xb8, 0xd5, 0xfe, 0xaa, 0x81, 0x39, 0x53,
			},
		},
		{
			title: "sha512",
			expected: []byte{
				0x12, 0x84, 0xb2, 0xd5, 0x21, 0x53, 0x51, 0x96,
				0xf2, 0x21, 0x75, 0xd5, 0xf5, 0x58, 0x10, 0x42,
				0x20, 0xa6, 0xad, 0x76, 0x80, 0xe7, 0x8b, 0x49,
				0xfa, 0x6f, 0x20, 0xe5, 0x7e, 0xa7, 0xb1, 0x85,
				0xd7, 0x1e, 0xc1, 0xed, 0xb1, 0x37, 0xe7, 0x0e,
				0xba, 0x52, 0x8d, 0xed, 0xb1, 0x41, 0xf5, 0xd2,
				0xf8, 0xbb, 0x53, 0x14, 0x9d, 0x26, 0x29, 0x32,
				0xb2, 0x7c, 0xf4, 0x1f, 0xed, 0x96, 0xaa, 0x7f,
			},
		},
	}

	store, err := OpenWithDB(context.Background(), model.NewTestDB(t))
	require.NoError(t, err)

	for _, tc := range testCases {
		t.Run(tc.title, func(t *testing.T) {
			store.cfg.HashAlg = tc.title
			ret := store.Digest(test_input)
			assert.Equal(t, tc.expected, ret)
		})
	}

	store.cfg.HashAlg = "foo"
	assert.Panics(t, func() { store.Digest(test_input) })
}

func TestStore_QueryCoRIMs(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	corims, err := store.QueryCoRIMs(nil)
	assert.NoError(t, err)
	assert.Len(t, corims, 3)
	assert.Equal(t, "cca-ref-plat", corims[0].ID.String())
}

func TestStore_QueryCoMIDs(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	comids, err := store.QueryCoMIDs(nil)
	assert.NoError(t, err)
	assert.Len(t, comids, 3)
	assert.Equal(t, uint(0), comids[0].TagIdentity.TagVersion)
}

func TestStore_QueryCoMIDEntities(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	comids, err := store.QueryCoMIDEntities(nil)
	assert.NoError(t, err)
	assert.Len(t, comids, 3)
	assert.Equal(t, "ACME Ltd.", comids[0].Name.String())
}

func TestStore_QueryCoRIMEntities(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	comids, err := store.QueryCoRIMEntities(nil)
	assert.ErrorIs(t, err, ErrNoMatch)
	assert.Len(t, comids, 0)
}

func TestStore_QueryKeyTriples(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	triples, err := store.QueryKeyTriples(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 1)
	assert.Equal(t,
		"AQcGBQQDAgEADw4NDAsKCQgXFhUUExIREB8eHRwbGhkY",
		triples[0].Environment.Instance.String(),
	)
}

func TestStore_QueryValueTriples(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	triples, err := store.QueryValueTriples(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 2)
	assert.Equal(t,
		comid.MustHexDecode(t, "7f454c4602010100000000000000000003003e00010000005058000000000000"),
		triples[0].Environment.Class.ClassID.Bytes(),
	)
}

func TestStore_QueryEnvironments(t *testing.T) {
	store := newStoreWithSampleCoRIMs(t)
	defer func() { assert.NoError(t, store.Close()) }()

	environments, err := store.QueryEnvironments(nil)
	assert.NoError(t, err)
	assert.Len(t, environments, 3)
	assert.Equal(t,
		comid.MustHexDecode(t, "7f454c4602010100000000000000000003003e00010000005058000000000000"),
		environments[0].Class.ClassID.Bytes(),
	)
}

func TestStore_QueryConditionalEndorsementTriples(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"cryptokeys.yaml":            cryptoKeysFixture,
		"digests.yaml":               digestsFixture,
		"environments.yaml":          environmentsFixture,
		"manifests.yaml":             manifestsFixture,
		"measurement_values.yaml":    measurementValuesFixture,
		"measurements.yaml":          measurementsFixture,
		"module_tags.yaml":           moduleTagsFixture,
		"stateful_environments.yaml": statefulEnvironmentsFixture,
		"triples.yaml":               triplesFixture,
	})
	defer func() { assert.NoError(t, db.Close()) }()

	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)

	triples, err := store.QueryConditionalEndorsementTriples(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 2)
	assert.Equal(t,
		comid.MustHexDecode(t, "3031323334353637303132333435363730313233343536373031323334353637"),
		triples[0].Conditions.Values[0].Environment.Class.ClassID.Bytes(),
	)
}

func TestStore_QueryConditionalEndorsementSeriesTriples(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"cryptokeys.yaml":            cryptoKeysFixture,
		"digests.yaml":               digestsFixture,
		"environments.yaml":          environmentsFixture,
		"manifests.yaml":             manifestsFixture,
		"measurement_values.yaml":    measurementValuesFixture,
		"measurements.yaml":          measurementsFixture,
		"module_tags.yaml":           moduleTagsFixture,
		"stateful_environments.yaml": statefulEnvironmentsFixture,
		"triples.yaml":               triplesFixture,
	})
	defer func() { assert.NoError(t, db.Close()) }()

	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)

	triples, err := store.QueryConditionalEndorsementSeriesTriples(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 2)
	assert.Equal(t,
		comid.MustHexDecode(t, "0001020304050607000102030405060700010203040506070001020304050607"),
		triples[0].CommonCondition.Environment.Class.ClassID.Bytes(),
	)
}

func TestStore_QueryTrustDependencyTriples(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"environments.yaml": environmentsFixture,
		"manifests.yaml":    manifestsFixture,
		"module_tags.yaml":  moduleTagsFixture,
		"triples.yaml":      triplesFixture,
	})
	defer func() { assert.NoError(t, db.Close()) }()

	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)

	triples, err := store.QueryTrustDependencyTriples(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 2)
	assert.Equal(t,
		comid.MustHexDecode(t, "3031323334353637303132333435363730313233343536373031323334353637"),
		triples[0].DomainID.Class.ClassID.Bytes(),
	)
}

func TestStore_QueryDomainMembershipTriples(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"environments.yaml": environmentsFixture,
		"manifests.yaml":    manifestsFixture,
		"module_tags.yaml":  moduleTagsFixture,
		"triples.yaml":      triplesFixture,
	})
	defer func() { assert.NoError(t, db.Close()) }()

	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)

	triples, err := store.QueryDomainMembershipTriples(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 2)
	assert.Equal(t,
		comid.MustHexDecode(t, "5051525354555657505152535455565750515253545556575051525354555657"),
		triples[0].DomainID.Class.ClassID.Bytes(),
	)
}

func TestStore_set_active(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"manifests.yaml":   manifestsFixture,
		"module_tags.yaml": moduleTagsFixture,
		"triples.yaml":     triplesFixture,
	})
	defer func() { assert.NoError(t, db.Close()) }()

	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)

	keyEntries, err := store.SetKeyTriplesActive(NewKeyTripleQuery(), true)
	assert.NoError(t, err)
	assert.Len(t, keyEntries, 2)
	assert.Equal(t, int64(2), keyEntries[1].TripleDbID)
	assert.False(t, keyEntries[1].IsActive)

	keyTriple := model.KeyTriple{ID: 2}
	err = keyTriple.Select(store.Ctx, store.DB)
	assert.NoError(t, err)
	assert.True(t, keyTriple.IsActive)

	valueEntries, err := store.SetValueTriplesActive(NewValueTripleQuery(), true)
	assert.NoError(t, err)
	assert.Len(t, valueEntries, 2)
	assert.Equal(t, int64(2), valueEntries[1].TripleDbID)
	assert.False(t, valueEntries[1].IsActive)

	valueTriple := model.ValueTriple{ID: 2}
	err = valueTriple.Select(store.Ctx, store.DB)
	assert.NoError(t, err)
	assert.True(t, valueTriple.IsActive)
}

func TestStore_transactions(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"manifests.yaml":   manifestsFixture,
		"module_tags.yaml": moduleTagsFixture,
		"triples.yaml":     triplesFixture,
	})
	defer func() { assert.NoError(t, db.Close()) }()

	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)

	triples, err := store.QueryValueTripleModels(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 2)

	err = triples[0].Delete(store.Ctx, store.DB)
	assert.NoError(t, err)

	triples, err = store.QueryValueTripleModels(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 1)

	txStore, err := store.BeginTx(nil)
	assert.NoError(t, err)

	err = triples[0].Delete(store.Ctx, txStore.DB)
	assert.NoError(t, err)

	err = txStore.Tx().Rollback()
	assert.NoError(t, err)

	assert.ErrorContains(t, txStore.Init(), "cannot Init via transaction")
	assert.ErrorContains(t, txStore.Migrate(), "cannot Migrate via transaction")
	assert.NoError(t, txStore.Close())

	triples, err = store.QueryValueTripleModels(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 1)

	store, err = OpenWithDB(context.Background(), model.NewTestDB(t))
	require.NoError(t, err)

	bytes, err := os.ReadFile("../../sample/corim/unsigned-cca-ref-plat.cbor")
	require.NoError(t, err)

	txStore, err = store.BeginTx(nil)
	assert.NoError(t, err)

	err = txStore.AddBytes(bytes, "test", true)
	assert.NoError(t, err)

	err = txStore.Tx().Rollback()
	assert.NoError(t, err)

	_, err = store.QueryValueTripleModels(nil)
	assert.ErrorIs(t, err, ErrNoMatch)

	txStore, err = store.BeginTx(nil)
	assert.NoError(t, err)

	err = txStore.AddBytes(bytes, "test", true)
	assert.NoError(t, err)

	err = txStore.Tx().Commit()
	assert.NoError(t, err)

	triples, err = store.QueryValueTripleModels(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 1)
}

func TestStore_VerifyAndAddBytes(t *testing.T) {
	db := model.NewTestDB(t)
	store, err := OpenWithDB(context.Background(), db)
	assert.NoError(t, err)
	defer func() { assert.NoError(t, store.Close()) }()

	bytes, err := os.ReadFile("../../sample/corim/signed-cca-ref-plat.cose")
	require.NoError(t, err)

	keys, err := util.KeyStoreFromJWKPath("../../sample/corim/key.pub.jwk")
	require.NoError(t, err)

	err = store.VerifyAndAddBytes(bytes, keys, "test", true)
	assert.NoError(t, err)

	triples, err := store.QueryValueTriples(nil)
	assert.NoError(t, err)
	assert.Len(t, triples, 1)

	badKey := `
	{
	  "kty": "EC",
	  "crv": "P-256",
	  "x": "b8XnCq7yxGzFIDw9zSkA7aAPtXzvKxGe5jliN4vqJpU",
	  "y": "RZJj7mOZMU4aFvPo-ZhB_C3wRTOr6YCfuJ_vI6XSEaw"
	}
	`

	keys, err = util.KeyStoreFromJWKBytes([]byte(badKey))
	require.NoError(t, err)

	err = store.VerifyAndAddBytes(bytes, keys, "test", true)
	assert.ErrorContains(t, err, "verification error")
}

func TestStore_AddToken(t *testing.T) {
	db := model.NewTestDB(t)
	store, err := OpenWithDB(context.Background(), db)
	assert.NoError(t, err)
	defer func() { assert.NoError(t, store.Close()) }()

	token := model.Token{
		ManifestID: "foo",
		Data:       []byte{0xde, 0xad, 0xbe, 0xef},
	}

	err = store.AddToken(&token)
	assert.NoError(t, err)

	token.ID = 0
	err = store.AddToken(&token)
	assert.ErrorContains(t, err, "token already in store")

	token.Data = []byte{0xc0, 0xde, 0xca, 0xfe}
	err = store.AddToken(&token)
	assert.ErrorContains(t, err, "token with manifest ID \"foo\" already in store")

	store.cfg.Force = true
	err = store.AddToken(&token)
	assert.NoError(t, err)

	buf, err := store.GetTokenBytes(token.ManifestID)
	assert.NoError(t, err)
	assert.NotEmpty(t, buf)
}

func TestStore_GetTokenBytes(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"tokens.yaml": tokensFixture,
	})
	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)
	defer func() { assert.NoError(t, store.Close()) }()

	buf, err := store.GetTokenBytes("cca-ref-plat")
	assert.NoError(t, err)
	assert.NotNil(t, buf)

	_, err = store.GetTokenBytes("invalid")
	assert.ErrorIs(t, err, ErrNoMatch)
}

func TestStore_QueryTokenModels(t *testing.T) {
	db := model.NewTestDBWithFixtures(t, map[string][]byte{
		"tokens.yaml": tokensFixture,
	})
	store, err := OpenWithDB(context.Background(), db)
	require.NoError(t, err)
	defer func() { assert.NoError(t, store.Close()) }()

	tokens, err := store.QueryTokenModels(nil)
	assert.NoError(t, err)
	assert.Len(t, tokens, 2)
}

func newStoreWithSampleCoRIMs(t *testing.T) *Store {
	db := model.NewTestDB(t)
	store, err := OpenWithDB(context.Background(), db)
	assert.NoError(t, err)

	for _, path := range []string{
		"../../sample/corim/unsigned-cca-ref-plat.cbor",
		"../../sample/corim/unsigned-cca-ref-realm.cbor",
		"../../sample/corim/unsigned-cca-ta.cbor",
	} {
		bytes, err := os.ReadFile(path)
		require.NoError(t, err)

		err = store.AddBytes(bytes, "cca", false)
		require.NoError(t, err)
	}

	return store
}
