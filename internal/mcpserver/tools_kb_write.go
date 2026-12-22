//nolint:goconst // JSON response field names are domain strings, not config constants
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 知识库的写类工具：建库 / 删库 / 往库里加服务器上的文件 / 删文件 / 重建索引。
//
// 这一组**全是危险动作**：改的是用户的知识库，执行前必须让用户点一下。
// 弹窗由 internal/confirm 的中间件（confirm.Guard）按 HTTP 方法与路径强制
// 触发，不在这里写任何确认逻辑——工具里写一遍、别处漏写就等于闸门形同虚设。
// 所以新增一个写工具时必须同时在 internal/confirm/rules.go 登记一条规则，
// 并在 registry.go 的 toolMetas 里标 Dangerous。
//
// 只读的检索类工具在 tools_search.go（search_knowledge_base / list_kb_*）。
func init() {
	register(toolsKBWrite)
}

func toolsKBWrite(srv *mcp.Server, gw *Gateway) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	addTool(srv, &mcp.Tool{
		Name: "create_kb_collection",
		Description: "Create a knowledge base collection. scope=global is visible from every project, scope=project " +
			"only from the current one. Requires UI confirmation (403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args createKBCollectionArgs) (*mcp.CallToolResult, any, error) {
		name := strings.TrimSpace(args.Name)
		if name == "" {
			return nil, nil, errors.New("name must not be empty")
		}
		scope := strings.ToLower(strings.TrimSpace(args.Scope))
		if scope == "" {
			scope = skillScopeProject
		}
		if scope != skillScopeGlobal && scope != skillScopeProject {
			return nil, nil, fmt.Errorf("unknown scope %q: use global or project", args.Scope)
		}
		body := map[string]any{"name": name, "scope": scope}
		if desc := strings.TrimSpace(args.Description); desc != "" {
			body["description"] = desc
		}
		var col kbCollectionWire
		if err := gw.Post(ctx, "/api/kb/collections", body, &col); err != nil {
			return nil, nil, errFromGateway(err)
		}
		res, err := textResult(toKBCollectionInfo(col))
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "delete_kb_collection",
		Description: "Delete a knowledge base collection together with all its documents, index entries and stored " +
			"copies. Cannot be undone. Destructive: requires UI confirmation (403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteKBCollectionArgs) (*mcp.CallToolResult, any, error) {
		if args.CollectionID <= 0 {
			return nil, nil, errors.New("collection_id must be a positive id from list_kb_collections")
		}
		var resp struct {
			Deleted bool `json:"deleted"`
		}
		path := "/api/kb/collections?id=" + strconv.FormatInt(args.CollectionID, 10)
		if err := gw.Delete(ctx, path, &resp); err != nil {
			return nil, nil, errFromGateway(err)
		}
		// 主进程只在真的删掉时回 2xx；deleted=false 说明这次什么都没动，照实报给模型。
		if !resp.Deleted {
			return nil, nil, fmt.Errorf("the server did not delete collection %d", args.CollectionID)
		}
		res, err := textResult(kbDeleteResult{OK: true, CollectionID: args.CollectionID})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "add_kb_document",
		Description: "Add a file that already exists on the server (a path under the current project) to a knowledge " +
			"base collection. The file is copied and indexed in the background. Requires UI confirmation " +
			"(403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args addKBDocumentArgs) (*mcp.CallToolResult, any, error) {
		if args.CollectionID <= 0 {
			return nil, nil, errors.New("collection_id must be a positive id from list_kb_collections")
		}
		path := strings.TrimSpace(args.Path)
		if path == "" {
			return nil, nil, errors.New("path is required: a file path inside the current project")
		}
		body := map[string]any{"collection_id": args.CollectionID, "path": path}
		var doc kbDocumentWire
		if err := gw.Post(ctx, "/api/kb/documents", body, &doc); err != nil {
			return nil, nil, errFromGateway(err)
		}
		res, err := textResult(toKBDocumentInfo(doc))
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "delete_kb_document",
		Description: "Delete one document from a knowledge base collection: its index entries and the stored copy go " +
			"with it, the original file on disk is untouched. Destructive: requires UI confirmation " +
			"(403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args deleteKBDocumentArgs) (*mcp.CallToolResult, any, error) {
		if args.DocumentID <= 0 {
			return nil, nil, errors.New("document_id must be a positive id from list_kb_documents")
		}
		var resp struct {
			Deleted bool `json:"deleted"`
		}
		path := "/api/kb/documents?id=" + strconv.FormatInt(args.DocumentID, 10)
		if err := gw.Delete(ctx, path, &resp); err != nil {
			return nil, nil, errFromGateway(err)
		}
		if !resp.Deleted {
			return nil, nil, fmt.Errorf("the server did not delete document %d", args.DocumentID)
		}
		res, err := textResult(kbDeleteResult{OK: true, DocumentID: args.DocumentID})
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "reindex_kb_collection",
		Description: "Queue one knowledge base collection for a full re-extract and re-index (use after changing the " +
			"embedding model, or when a document failed). Returns immediately; indexing runs in the background. " +
			"Requires UI confirmation (403 = declined, 409 = timed out/away).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args reindexKBCollectionArgs) (*mcp.CallToolResult, any, error) {
		if args.CollectionID <= 0 {
			return nil, nil, errors.New("collection_id must be a positive id from list_kb_collections")
		}
		body := map[string]any{"collection_id": args.CollectionID}
		var resp struct {
			Queued bool `json:"queued"`
		}
		if err := gw.Post(ctx, "/api/kb/reindex", body, &resp); err != nil {
			return nil, nil, errFromGateway(err)
		}
		res, err := textResult(kbReindexResult{
			OK:           true,
			CollectionID: args.CollectionID,
			Queued:       resp.Queued,
		})
		return res, nil, err
	})
}

// ── 参数与返回 ────────────────────────────────────────────────────────────────

type createKBCollectionArgs struct {
	Name        string `json:"name" jsonschema:"知识库名称，不超过 100 字"`
	Description string `json:"description,omitempty" jsonschema:"说明（可选）"`
	Scope       string `json:"scope,omitempty" jsonschema:"global（任何项目可见）或 project（仅当前项目）；缺省为 project"`
}

type deleteKBCollectionArgs struct {
	CollectionID int64 `json:"collection_id" jsonschema:"要删除的知识库 id，从 list_kb_collections 取"`
}

type addKBDocumentArgs struct {
	CollectionID int64  `json:"collection_id" jsonschema:"目标知识库 id，从 list_kb_collections 取"`
	Path         string `json:"path" jsonschema:"服务器上的文件路径（当前项目内的相对或绝对路径）"`
}

type deleteKBDocumentArgs struct {
	DocumentID int64 `json:"document_id" jsonschema:"要删除的文档 id，从 list_kb_documents 取"`
}

type reindexKBCollectionArgs struct {
	CollectionID int64 `json:"collection_id" jsonschema:"要重建的知识库 id，从 list_kb_collections 取"`
}

// kbCollectionWire 是 /api/kb/collections 返回的一个知识库。
type kbCollectionWire struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Scope       string `json:"scope"`
	Description string `json:"description"`
	DocCount    int    `json:"doc_count"`
	FailedCount int    `json:"failed_count"`
}

func toKBCollectionInfo(c kbCollectionWire) kbCollectionInfo {
	return kbCollectionInfo(c)
}

// kbDocumentWire 是 /api/kb/documents 返回的一篇文档。
type kbDocumentWire struct {
	ID         int64  `json:"id"`
	Collection int64  `json:"collection_id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	ChunkCount int    `json:"chunk_count"`
}

func toKBDocumentInfo(d kbDocumentWire) kbDocumentInfo {
	return kbDocumentInfo{
		ID:         d.ID,
		Title:      d.Title,
		Status:     d.Status,
		Error:      d.Error,
		ChunkCount: d.ChunkCount,
	}
}

type kbDeleteResult struct {
	OK           bool  `json:"ok" jsonschema:"是否删除成功"`
	CollectionID int64 `json:"collection_id,omitempty" jsonschema:"被删除的知识库 id"`
	DocumentID   int64 `json:"document_id,omitempty" jsonschema:"被删除的文档 id"`
}

type kbReindexResult struct {
	OK           bool  `json:"ok" jsonschema:"是否已提交重建"`
	CollectionID int64 `json:"collection_id" jsonschema:"重建的知识库 id"`
	Queued       bool  `json:"queued" jsonschema:"是否已排队；false 表示服务端没有接受这次重建"`
}
