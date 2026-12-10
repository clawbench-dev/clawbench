package apphost

import "strings"

// CapabilityTransport 是一项能力在网线上的请求体形状。
//
// 只用 "Invoke bool" 说不出"能调到、但不是 JSON"这种情形：file.upload 只吃
// multipart，放行到 JSON 代发入口必然落到"文件太大或格式不对"，把人指向错误
// 的方向。形状写进表里，入口按形状放行/拒绝，文档也能如实写"走哪条通道"。
type CapabilityTransport string

const (
	// TransportJSON 是 {"capability":..., "payload":...} 的 JSON 体。
	TransportJSON CapabilityTransport = "json"
	// TransportMultipart 是 multipart/form-data：只有专用表单入口（/_upload）能收。
	TransportMultipart CapabilityTransport = "multipart"
	// TransportNone 表示没有网线入口：目前只有声明了但未接线（Reserved）的能力。
	TransportNone CapabilityTransport = "none"
)

// CapabilitySpec 描述一项平台能力：谁可以用、用什么方式用。
//
// 这张表是"能力有哪些、谁能用"的唯一事实来源。清单校验、SDK 覆盖检查、文档
// 能力表都从这里读，不再各自维护一份名单。
type CapabilitySpec struct {
	// Name 是清单里写的字符串。
	Name string
	// Summary 是给开发者看的一句话。
	Summary string
	// Transport 是调用它时请求体的形状。只有 TransportJSON 的能力能走
	// JSON 代发（/invoke）与 JSON 后端入口；multipart 的只能走专用表单入口。
	Transport CapabilityTransport
	// Invoke 为 true 表示纯前端页面可以经 /api/apps/<id>/invoke 代发。
	// 它与 Transport 是两件事：share.link 是 JSON 但不许页面代发；
	// file.upload 页面能传，但走 /_upload 表单，不走代发。
	Invoke bool
	// Backend 为 true 表示带后台应用可以凭作用域令牌直接调平台接口。
	Backend bool
	// Card 为 true 表示聊天卡片的模块可以使用（卡片在宿主页面里运行，
	// 调用由宿主代发）。
	Card bool
	// Reserved 表示能力名被接受但还没有任何入口实现它。执行器里没有它的
	// case，调用会得到明确的 501，而不是"未知能力"。
	Reserved bool
	// SDKMethods 是 Go SDK（sdk/go）里实现这项能力的方法名。
	//
	// 它是"表里有能力、SDK 却没封装"的对照：有测试保证表里每个 Backend 能力
	// 的方法都真实存在；漏了就是应用作者被迫手写 HTTP。
	SDKMethods []string
}

// capabilitySpecs 是全部能力。新增能力只在这里加一行，并在 handler 的
// 执行器里加一个 case——两处漏一处，测试会红。
var capabilitySpecs = []CapabilitySpec{
	{
		Name:       CapabilityAppSelf,
		Summary:    "问平台「我是谁、在哪个项目、有哪些能力」",
		Transport:  TransportJSON,
		Invoke:     true,
		Backend:    true,
		Card:       true,
		SDKMethods: []string{"Self"},
	},
	{
		Name:       CapabilityFileRead,
		Summary:    "读当前项目里的一个文件（最多 256KB）",
		Transport:  TransportJSON,
		Invoke:     true,
		Backend:    true,
		Card:       true,
		SDKMethods: []string{"ReadFile"},
	},
	{
		Name:       CapabilityFileList,
		Summary:    "列当前项目里的一层目录",
		Transport:  TransportJSON,
		Invoke:     true,
		Backend:    true,
		Card:       true,
		SDKMethods: []string{"ListFiles"},
	},
	{
		Name:      CapabilityFileWrite,
		Summary:   "写文件（预留：目前没有任何通道能调它）",
		Transport: TransportNone,
		Invoke:    false,
		Backend:   false,
		Card:      false,
		// No entry exposes file.write yet. A hosted app writes its own workspace
		// with ordinary file I/O; the platform channel exists for a future
		// project-write capability with its own permission model. Unknown names
		// are still rejected; this one is deliberately declared-but-unwired.
		Reserved: true,
	},
	{
		Name:       CapabilityFileUpload,
		Summary:    "上传一张图片，拿回项目里的相对路径（multipart，不是 JSON）",
		Transport:  TransportMultipart,
		Invoke:     false,
		Backend:    true,
		Card:       false,
		SDKMethods: []string{"UploadImage"},
		// 页面能传，但不是经 /invoke：走 /api/apps/<id>/_upload 的 multipart
		// 桥（ServeAppUploadByID）。Invoke 为 false 正是为了不让 JSON 代发
		// 放行它——那条路没有文件，只会给出"太大或格式不对"的错。
	},
	{
		Name:       CapabilityAIAsk,
		Summary:    "问 AI 一句话，不建会话、不写对话历史",
		Transport:  TransportJSON,
		Invoke:     true,
		Backend:    true,
		Card:       true,
		SDKMethods: []string{"Ask", "AskStream"},
	},
	{
		Name:       CapabilityNotify,
		Summary:    "往通知中心写一条（只能写）",
		Transport:  TransportJSON,
		Invoke:     true,
		Backend:    true,
		Card:       true,
		SDKMethods: []string{"Notify"},
	},
	{
		Name:       CapabilityShare,
		Summary:    "给 workspace 里的文件生成免登录只读链接",
		Transport:  TransportJSON,
		Invoke:     false,
		Backend:    true,
		Card:       false,
		SDKMethods: []string{"Share"},
	},
	{
		Name:       CapabilityScript,
		Summary:    "在 workspace 里跑一小段脚本（不是沙箱）",
		Transport:  TransportJSON,
		Invoke:     false,
		Backend:    true,
		Card:       false,
		SDKMethods: []string{"RunScript"},
	},
	{
		Name:       CapabilityChatInject,
		Summary:    "把文字和图片放进聊天输入框（不发送）",
		Transport:  TransportJSON,
		Invoke:     true,
		Backend:    true,
		Card:       false,
		SDKMethods: []string{"InjectChat", "InjectChatWithFiles"},
	},
	{
		Name:       CapabilityTaskWrite,
		Summary:    "注册只跑脚本的定时任务",
		Transport:  TransportJSON,
		Invoke:     true,
		Backend:    true,
		Card:       false,
		SDKMethods: []string{"CreateTask"},
	},
	{
		Name:      CapabilityCardRead,
		Summary:   "读一张卡片背后的数据（纯前端按 id 取数）",
		Transport: TransportJSON,
		Invoke:    true,
		Backend:   false,
		Card:      true,
		// 带后台应用的卡片不经过这张表：它用清单里的 readPath，由前端直接
		// 代理到应用自己的后端。所以这里没有后端通道，也就没有 SDK 方法。
	},
	{
		Name:      CapabilityNetFetch,
		Summary:   "按清单里声明的地址访问外部服务（地址由清单定死，应用只能报名字）",
		Transport: TransportJSON,
		Invoke:    true,
		Backend:   true,
		Card:      true,
		// 与 file.upload 同一处：不走 Go SDK。出站调用是一次普通 HTTP 请求，
		// 应用自己写三行就有；SDK 里再封一层只会让作者多学一套东西。
		SDKMethods: nil,
	},
}

// ReachableFromPage 表示应用页面有没有通道能调到这项能力。
//
// 两条路都算：JSON 代发（Invoke），或它自己的专用表单入口（multipart 走
// /_upload）。判断"纯前端能不能用"必须用它，不能只看 Invoke——文档里那张
// 路线表就是按这个口径算的，测试也从这里取。
func (s CapabilitySpec) ReachableFromPage() bool {
	return s.Invoke || s.Transport == TransportMultipart
}

// CapabilitySpecs 返回全部能力（按名字查找用 CapabilitySpec）。
func CapabilitySpecs() []CapabilitySpec {
	out := make([]CapabilitySpec, len(capabilitySpecs))
	copy(out, capabilitySpecs)
	return out
}

// LookupCapability 按名字找能力；大小写不敏感，与清单校验一致。
func LookupCapability(name string) (CapabilitySpec, bool) {
	for _, c := range capabilitySpecs {
		if strings.EqualFold(c.Name, name) {
			return c, true
		}
	}
	return CapabilitySpec{}, false
}
