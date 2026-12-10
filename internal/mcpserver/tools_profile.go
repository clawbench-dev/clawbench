package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"clawbench/internal/model"
)

// 身份与偏好：user.nickname（智能体怎么称呼你，会议里也用它显示名字）与
// user.profile（一段自我描述，会注入每个智能体的系统提示词）。
//
// 只碰 user 这一段：PATCH /api/config 还能改密码、TLS、端口与各类密钥，
// 本工具绝不能长成通用的「改配置」入口（见 tools_config.go 顶部的说明）。

func init() {
	register(toolsUserProfile)
}

// userConfigView 只取 GET /api/config 的 user 段。
type userConfigView struct {
	User struct {
		Nickname string `json:"nickname"`
		Profile  string `json:"profile"`
	} `json:"user"`
}

// UserProfile 是身份的对外形状。
type UserProfile struct {
	Nickname string `json:"nickname" jsonschema:"智能体与会议怎么称呼你；空表示未设置"`
	Profile  string `json:"profile" jsonschema:"自我介绍（角色、擅长、偏好），会注入每个智能体的系统提示词；最多 4000 字"`
}

// UpdateUserProfileArgs 是 update_user_profile 的参数。指针表示「是否修改」：
// nil 不改，非 nil 写入（包括空串，空串表示清空）。
type UpdateUserProfileArgs struct {
	Nickname *string `json:"nickname,omitempty" jsonschema:"新的称谓；空串表示清空"`
	Profile  *string `json:"profile,omitempty" jsonschema:"新的自我介绍；空串表示清空，最多 4000 字"`
}

func fetchUserProfile(ctx context.Context, gw *Gateway) (UserProfile, error) {
	var cfg userConfigView
	if err := gw.Get(ctx, "/api/config", &cfg); err != nil {
		return UserProfile{}, err
	}
	return UserProfile{Nickname: cfg.User.Nickname, Profile: cfg.User.Profile}, nil
}

func toolsUserProfile(srv *mcp.Server, gw *Gateway) {
	addTool(srv, &mcp.Tool{
		Name: "get_user_profile",
		Description: "Show the user's identity settings: nickname (how agents and meetings address the user) and the " +
			"self-description injected into every agent's system prompt. Read it before update_user_profile.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		p, err := fetchUserProfile(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(p)
		return res, nil, err
	})

	addTool(srv, &mcp.Tool{
		Name: "update_user_profile",
		Description: "Change the user's nickname and/or self-description; only the fields you pass are changed. " +
			"Empty string clears a field. The nickname is also the meeting display name and must not collide with an " +
			"agent name. Requires UI confirmation (403 = declined, 409 = timed out/away; blocks up to ~2 min).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args UpdateUserProfileArgs) (*mcp.CallToolResult, any, error) {
		body := map[string]any{}
		user := map[string]any{}
		if args.Nickname != nil {
			if err := validateNickname(*args.Nickname); err != nil {
				return nil, nil, err
			}
			user["nickname"] = *args.Nickname
		}
		if args.Profile != nil {
			if err := validateProfile(*args.Profile); err != nil {
				return nil, nil, err
			}
			user["profile"] = *args.Profile
		}
		if len(user) == 0 {
			return nil, nil, fmt.Errorf("没有要修改的字段：传 nickname 或 profile")
		}
		body["user"] = user

		if err := gw.Patch(ctx, "/api/config", body, nil); err != nil {
			// PATCH 是原子的；明说未变更，避免模型以为改了一半又去重试。
			return nil, nil, fmt.Errorf("写入身份与偏好失败，配置未变更: %w", err)
		}
		// 回读而不是回显请求：服务端会去空白、校验重名，真实结果只有它知道。
		p, err := fetchUserProfile(ctx, gw)
		if err != nil {
			return nil, nil, err
		}
		res, err := textResult(p)
		return res, nil, err
	})
}

// validateNickname 复刻主进程的规则，在发请求（会弹确认）之前先挡掉明显错误。
//
// 与 handler.validUserNickname 同口径：空值合法（表示未设置），限长 32 字符，
// 拒绝协议分隔符（引号、尖括号、逗号）与控制字符。
func validateNickname(s string) error {
	if utf8.RuneCountInString(s) > model.MaxUserNicknameRunes {
		return fmt.Errorf("称谓最多 %d 个字", model.MaxUserNicknameRunes)
	}
	for _, r := range s {
		if r == '"' || r == '<' || r == '>' || r == ',' || r < 0x20 || r == 0x7f {
			return fmt.Errorf("称谓不能包含引号、尖括号、逗号或控制字符")
		}
	}
	return nil
}

// validateProfile 与 handler.validUserProfile 同口径：限长 4000 字，空值合法。
func validateProfile(s string) error {
	if utf8.RuneCountInString(strings.TrimSpace(s)) > model.MaxUserProfileRunes {
		return fmt.Errorf("自我介绍最多 %d 个字", model.MaxUserProfileRunes)
	}
	return nil
}
