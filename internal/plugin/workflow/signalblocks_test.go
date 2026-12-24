package workflow

// 引擎私有信号块的测试构造器（cb-schedule 围栏 + 一个 JSON 对象）。

func routeBlock(v string) string {
	return "```cb-schedule\n{\"schedule\":\"workflow-route\",\"data\":{\"route\":\"" + v + "\"}}\n```"
}

func clarifyDoneBlock() string {
	return "```cb-schedule\n{\"schedule\":\"clarify-done\"}\n```"
}
