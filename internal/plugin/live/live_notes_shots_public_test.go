package live

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/livenotes"
	"clawbench/internal/sharecore"
	"clawbench/internal/sharestore"
	"clawbench/internal/store"
)

// realPNG encodes a decodable image: the upload path only sniffs magic bytes,
// but the image endpoint actually decodes, so the fixture has to be valid.
func realPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))))
	return buf.Bytes()
}

// uploadShot stores one frame through the real handler and returns the row the
// server created (its id is what every read path addresses).
func uploadShot(t *testing.T, project, token string, body []byte) livenotes.LiveNoteShot {
	t.Helper()
	rec := httptest.NewRecorder()
	ServeLiveShareNoteShot(rec, shotUpload(t, project, map[string]string{
		"token": token, "clientShotId": "c1", "reason": "manual", "at": "1700000001000",
	}, body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var shot livenotes.LiveNoteShot
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &shot))
	return shot
}

// The record a member opens must carry the frames, not just the text: the
// transcript is supposed to read the same on both sides.
func TestServeShareLiveNotes_RecordCarriesShots(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	uploadShot(t, project, token, realPNG(t, 4, 3))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/share/"+token+"/notes?since=0&full=1", http.NoBody)
	ServeShareLiveNotes(rec, req, token)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var payload liveNotesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Len(t, payload.Shots, 1)
	assert.Positive(t, payload.Shots[0].ID)
	assert.Equal(t, "manual", payload.Shots[0].Reason)
	// The stored name is a path inside the publisher's project: viewers address
	// a frame by id, so the name never travels.
	assert.Empty(t, payload.Shots[0].FileName)
}

// The live poll runs every few seconds and the viewer already watches the
// picture: frames belong to the record only.
func TestServeShareLiveNotes_LivePollHasNoShots(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	uploadShot(t, project, token, realPNG(t, 4, 3))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/share/"+token+"/notes?since=0", http.NoBody)
	ServeShareLiveNotes(rec, req, token)

	require.Equal(t, http.StatusOK, rec.Code)
	var payload liveNotesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	assert.Empty(t, payload.Shots)
}

// A frame ref may be an absolute path on the publisher's machine. The viewer
// gets the base name — enough to follow the transcript, not enough to learn
// where the project lives.
func TestServeShareLiveNotes_RedactsShotRefPath(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)

	rec := httptest.NewRecorder()
	ServeLiveShareNoteShot(rec, shotUpload(t, project, map[string]string{
		"token": token, "clientShotId": "c-file", "reason": "file",
		"ref": `C:\work\secret\docs\arch.md`,
	}, realPNG(t, 4, 3)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = httptest.NewRecorder()
	ServeShareLiveNotes(rec, httptest.NewRequest(http.MethodGet, "/api/share/"+token+"/notes?full=1", http.NoBody), token)

	var payload liveNotesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Len(t, payload.Shots, 1)
	assert.Equal(t, "arch.md", payload.Shots[0].Ref)
}

func TestServeShareLiveNoteShotImage_ServesThumbnail(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	shot := uploadShot(t, project, token, realPNG(t, 40, 30))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/share/"+token+"/notes/shot?id="+strconv.FormatInt(shot.ID, 10)+"&w=100",
		http.NoBody,
	)
	ServeShareLiveNoteShotImage(rec, req, token)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
	assert.NotEmpty(t, rec.Body.Bytes())
}

// The id is scoped to the meeting: knowing another meeting's frame id must not
// read its picture.
func TestServeShareLiveNoteShotImage_RejectsForeignMeeting(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	shot := uploadShot(t, project, token, realPNG(t, 4, 3))

	// A second meeting in a DIFFERENT project: the registry hands back the
	// existing room for the same project, so reusing it would test nothing.
	other := createShotMeeting(t, t.TempDir())
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/share/"+other+"/notes/shot?id="+strconv.FormatInt(shot.ID, 10),
		http.NoBody,
	)
	ServeShareLiveNoteShotImage(rec, req, other)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestServeShareLiveNoteShotImage_RejectsUnknownID(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/share/"+token+"/notes/shot?id=999999", http.NoBody)
	ServeShareLiveNoteShotImage(rec, req, token)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// The owner's record must not depend on the publication switch. The room is
// what used to let the owner through the public endpoint; once it is gone and
// the record was never published, every picture in the transcript answered
// 404 while the text still rendered — the exact "broken image" the record
// showed after a meeting ended.
func TestServeLiveNoteShotImage_OwnerKeepsFramesAfterRoomEnds(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	shot := uploadShot(t, project, token, realPNG(t, 40, 30))
	// The meeting ends: the in-memory room is torn down, the record remains.
	LiveRegistry.Delete(token)

	// A stranger's path now follows the (off) publication switch.
	pub := httptest.NewRecorder()
	ServeShareLiveNoteShotImage(pub, httptest.NewRequest(
		http.MethodGet,
		"/api/share/"+token+"/notes/shot?id="+strconv.FormatInt(shot.ID, 10),
		http.NoBody,
	), token)
	require.Equal(t, http.StatusNotFound, pub.Code)

	// The owner still reads their own frame.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/live-share/notes/shot/image?token="+token+"&id="+strconv.FormatInt(shot.ID, 10)+"&w=100",
		http.NoBody,
	)
	req.AddCookie(shotProjectCookie(project))
	ServeLiveNoteShotImage(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
	assert.NotEmpty(t, rec.Body.Bytes())
}

// The owner endpoint is authenticated, but authentication alone is not enough:
// a token from another project must stay unreadable, exactly like the list and
// delete endpoints.
func TestServeLiveNoteShotImage_RejectsForeignProject(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	shot := uploadShot(t, project, token, realPNG(t, 4, 3))
	LiveRegistry.Delete(token)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/live-share/notes/shot/image?token="+token+"&id="+strconv.FormatInt(shot.ID, 10),
		http.NoBody,
	)
	req.AddCookie(shotProjectCookie(t.TempDir()))
	ServeLiveNoteShotImage(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// The owner endpoint is a read. A write must be refused before any lookup, and
// it is the method check (not the ownership check) that has to answer: the
// refusal must not depend on which record the caller named.
func TestServeLiveNoteShotImage_RejectsNonReadMethods(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)

	for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPut} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method,
			"/api/live-share/notes/shot/image?token="+token+"&id=1", http.NoBody)
		req.AddCookie(shotProjectCookie(project))
		ServeLiveNoteShotImage(rec, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, method)
	}
}

// `id` is the row address; anything that is not a positive integer can never
// name a stored frame, so it is a 404 rather than a decode error surfacing as
// a 500 (or, worse, ParseInt's 0 reaching the query).
func TestServeLiveNoteShotImage_RejectsMissingOrUnparsableID(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	uploadShot(t, project, token, realPNG(t, 4, 3))

	for _, query := range []string{
		"token=" + token,
		"token=" + token + "&id=",
		"token=" + token + "&id=abc",
		"token=" + token + "&id=0",
		"token=" + token + "&id=-3",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/live-share/notes/shot/image?"+query, http.NoBody)
		req.AddCookie(shotProjectCookie(project))
		ServeLiveNoteShotImage(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code, query)
	}
}

// The project cookie is what makes the caller the owner. Without it the request
// is unauthenticated and must not be answered with an image — the token alone is
// not a credential on this endpoint (that is what the public path is for).
func TestServeLiveNoteShotImage_RejectsWithoutProjectScope(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	shot := uploadShot(t, project, token, realPNG(t, 4, 3))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/api/live-share/notes/shot/image?token="+token+"&id="+strconv.FormatInt(shot.ID, 10),
		http.NoBody)
	ServeLiveNoteShotImage(rec, req)

	assert.NotEqual(t, http.StatusOK, rec.Code, "a request with no project scope must not read a frame")
}

// 归档记录的公开端点：先看「是否公开」的开关，再看访问密码。
// 会议房间关了之后（归档状态）不公开就 404，公开了没解锁就 401，解锁才给内容。
func TestServeShareLiveNoteShotImage_ArchivedRecordGate(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	shot := uploadShot(t, project, token, realPNG(t, 4, 3))
	// 会议结束：房间销毁，只剩归档记录。
	LiveRegistry.Delete(token)
	require.Nil(t, LiveRegistry.Get(token))

	shotURL := "/api/share/" + token + "/notes/shot?id=" + strconv.FormatInt(shot.ID, 10)

	// 没公开 → 404（不泄露「这个记录存在」）。
	rec := httptest.NewRecorder()
	ServeShareLiveNoteShotImage(rec, httptest.NewRequest(http.MethodGet, shotURL, http.NoBody), token)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// 公开但设了密码：没解锁 → 401。
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, livenotes.SetMeetingShareEnabled(projectID, token, true))
	hash, err := sharecore.HashPassword("meet-pass")
	require.NoError(t, err)
	_, err = sharestore.UpdateShareSecurity(sharestore.ShareKindMeeting, token, &hash, false, nil)
	require.NoError(t, err)

	rec = httptest.NewRecorder()
	ServeShareLiveNoteShotImage(rec, httptest.NewRequest(http.MethodGet, shotURL, http.NoBody), token)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// 带上解锁 cookie → 200 出图。
	req := httptest.NewRequest(http.MethodGet, shotURL, http.NoBody)
	req.AddCookie(&http.Cookie{
		Name:  sharecore.UnlockCookieName,
		Value: sharecore.UnlockCookieValue(token, hash),
	})
	rec = httptest.NewRecorder()
	ServeShareLiveNoteShotImage(rec, req, token)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))

	// 非法 token → 404（连库都不查）。
	rec = httptest.NewRecorder()
	ServeShareLiveNoteShotImage(rec, httptest.NewRequest(http.MethodGet, shotURL, http.NoBody), "bad token!")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// 归档会议的 notes 端点同样过「公开 → 密码」两道门。
func TestServeShareLiveNotes_ArchivedRecordGate(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	token := createShotMeeting(t, project)
	LiveRegistry.Delete(token)

	notesURL := "/api/share/" + token + "/notes?since=0"

	rec := httptest.NewRecorder()
	ServeShareLiveNotes(rec, httptest.NewRequest(http.MethodGet, notesURL, http.NoBody), token)
	assert.Equal(t, http.StatusNotFound, rec.Code, "没公开的归档记录不能被读")

	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, livenotes.SetMeetingShareEnabled(projectID, token, true))
	hash, err := sharecore.HashPassword("meet-pass")
	require.NoError(t, err)
	_, err = sharestore.UpdateShareSecurity(sharestore.ShareKindMeeting, token, &hash, false, nil)
	require.NoError(t, err)

	rec = httptest.NewRecorder()
	ServeShareLiveNotes(rec, httptest.NewRequest(http.MethodGet, notesURL, http.NoBody), token)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "设了密码就必须先解锁")

	req := httptest.NewRequest(http.MethodGet, notesURL, http.NoBody)
	req.AddCookie(&http.Cookie{
		Name:  sharecore.UnlockCookieName,
		Value: sharecore.UnlockCookieValue(token, hash),
	})
	rec = httptest.NewRecorder()
	ServeShareLiveNotes(rec, req, token)
	assert.Equal(t, http.StatusOK, rec.Code)
}

// 发布者不在的「孤儿房间」：观众不能挂上去（没人在发布，挂上去只会等到黑屏）。
// 这个守卫在密码检查之前，所以即使没设密码也必须 404。
func TestServeLiveShareSignal_OrphanRoomIsNotFound(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()

	room, err := LiveRegistry.Create(projPath(project), "孤儿房间")
	require.NoError(t, err)
	// 故意不挂发布者。

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/api/live-share/signal?token="+room.Token()+"&name=观众", http.NoBody)
	LiveShareSignalWS(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code, "没有发布者的房间不该让观众接入")
}

// 观众接入（/api/live-share/signal）也要过访问密码：设了密码没解锁就是 401。
// 发布者在线（房间是活的）也要拦——密码是给观众的，不是给发布者的。
func TestLiveShareSignal_ViewerBlockedByPassword(t *testing.T) {
	db := setupLiveNotesDB(t)
	defer func() { _ = db.Close() }()
	resetLiveRegistry(t)
	project := t.TempDir()
	room, err := LiveRegistry.Create(projPath(project), "有密码的会议")
	require.NoError(t, err)
	token := room.Token()
	projectID, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	require.NoError(t, livenotes.StartLiveNote(token, projectID, "有密码的会议", 1_700_000_000_000))
	// 发布者在线，房间是活的（否则会先在 404 那一步返回）。
	room.SetPublisher(&recordingSink{})

	hash, err := sharecore.HashPassword("meet-pass")
	require.NoError(t, err)
	_, err = sharestore.UpdateShareSecurity(sharestore.ShareKindMeeting, token, &hash, false, nil)
	require.NoError(t, err)

	// 没带解锁 cookie：观众被拦在 401。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/api/share/"+token+"/signal?name=观众", http.NoBody)
	LiveShareSignalWS(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "设了密码就必须先解锁才能接入")
}
