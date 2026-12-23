package kb

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFacadeAllCollectionIDsAndExists(t *testing.T) {
	setTestGlobalsNoStore(t)
	_, err := AllCollectionIDs()
	require.ErrorIs(t, err, ErrUnavailable)
	// 无库时保守地认为集合仍存在，避免误清专家清单。
	require.True(t, CollectionExists(42))

	st := newTestStore(t)
	setTestGlobals(t, st)
	id1, err := st.CreateCollection(Collection{Name: "库一", Scope: ScopeGlobal})
	require.NoError(t, err)
	id2, err := st.CreateCollection(Collection{Name: "库二", Scope: ScopeGlobal})
	require.NoError(t, err)

	ids, err := AllCollectionIDs()
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{id1, id2}, ids)
	require.True(t, CollectionExists(id1))
	require.False(t, CollectionExists(id1+id2+999))

	// 查询失败时同样保守返回 true。
	_, err = st.db.Exec(`DROP TABLE kb_collections`)
	require.NoError(t, err)
	require.True(t, CollectionExists(id1))
}

func TestStoreAllCollectionIDsErrors(t *testing.T) {
	t.Run("query error", func(t *testing.T) {
		st := newTestStore(t)
		_, err := st.db.Exec(`DROP TABLE kb_collections`)
		require.NoError(t, err)
		_, err = st.AllCollectionIDs()
		require.Error(t, err)
		require.Contains(t, err.Error(), "list all collection ids")
	})

	t.Run("scan error", func(t *testing.T) {
		st := newTestStore(t)
		_, err := st.db.Exec(`DROP TABLE kb_collections`)
		require.NoError(t, err)
		_, err = st.db.Exec(`CREATE TABLE kb_collections (id TEXT)`)
		require.NoError(t, err)
		_, err = st.db.Exec(`INSERT INTO kb_collections (id) VALUES ('not-a-number')`)
		require.NoError(t, err)
		_, err = st.AllCollectionIDs()
		require.Error(t, err)
	})
}

func TestDeleteUsageTableErrors(t *testing.T) {
	setupDoc := func(t *testing.T, st *Store) (int64, int64) {
		t.Helper()
		colID, err := st.CreateCollection(Collection{Name: "手册", Scope: ScopeGlobal})
		require.NoError(t, err)
		docID, err := st.AddDocument(Document{
			CollectionID: colID,
			Title:        "a.pdf",
			StoredPath:   "/tmp/a.pdf",
			Ext:          ".pdf",
			SizeBytes:    10,
			ContentHash:  "hash-usage",
			Status:       StatusPending,
		})
		require.NoError(t, err)
		_, err = st.db.Exec(`DROP TABLE kb_document_usage`)
		require.NoError(t, err)
		return colID, docID
	}

	t.Run("delete collection", func(t *testing.T) {
		st := newTestStore(t)
		colID, _ := setupDoc(t, st)
		err := st.DeleteCollection(colID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "delete document usage")
	})

	t.Run("delete document", func(t *testing.T) {
		st := newTestStore(t)
		_, docID := setupDoc(t, st)
		_, err := st.DeleteDocument(docID)
		require.Error(t, err)
		require.Contains(t, err.Error(), "delete document usage")
	})
}
