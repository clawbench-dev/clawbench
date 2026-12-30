# 文本编码测试样例

用于手动验证「文件预览 / 快捷预览」的编码选择与自动探测。每个文件的内容语义相近，
只是编码不同，在预览工具栏的编码下拉里可以逐个对照。

| 文件 | 实际编码 | 自动探测结果 | 说明 |
| --- | --- | --- | --- |
| `utf8.txt` | UTF-8 | UTF-8 | 最常见的纯 UTF-8 中文 |
| `utf8-bom.txt` | UTF-8（带 BOM） | UTF-8 | BOM 会被识别并剥离 |
| `gbk.txt` | GBK | GB18030 | GBK 是 GB18030 的子集，显示正常 |
| `gb18030.txt` | GB18030 | GB18030 | 含四字节区字符（𠮷、😀） |
| `big5.txt` | Big5 | Big5 | 繁体中文 |
| `utf16le.txt` | UTF-16 LE（带 BOM） | UTF-16LE | 保存后应仍带 BOM |
| `utf16be.txt` | UTF-16 BE（带 BOM） | UTF-16BE | 同上 |
| `shift_jis.txt` | Shift_JIS | Shift_JIS | 日文 |
| `euc-jp.txt` | EUC-JP | EUC-JP | 日文（另一种编码） |
| `euc-kr.txt` | EUC-KR | EUC-KR | 韩文 |
| `iso-8859-1.txt` | ISO-8859-1 | ISO-8859-1 | 法文 |
| `iso-8859-7.txt` | ISO-8859-7 | ISO-8859-7 | 希腊文 |
| `windows-1250.txt` | Windows-1250 | GB18030（乱码） | 短样本置信度不足，**需手动选 Windows-1250** |
| `windows-1251.txt` | Windows-1251 | GB18030（乱码） | 同上，**需手动选 Windows-1251** |
| `utf8-one-bad-byte.txt` | UTF-8（末尾多一个坏字节） | UTF-8 | 容忍坏字节，仅末尾显示 U+FFFD |
| `ascii.txt` | ASCII | UTF-8 | 纯 ASCII，UTF-8 与 ASCII 等价 |

## 手动检查点

1. 打开 `gbk.txt`：不选编码应直接显示正常中文；文件详情里编码行显示「GB18030」。
2. 打开该文件的「文件详情」（点文件名或工具栏「更多 → 文件详情」），在编码下拉里切到 UTF-8：内容立即变成乱码；切回「自动」恢复。
3. 打开 `windows-1251.txt`：自动结果是乱码，在文件详情的编码下拉里选 Windows-1251 后恢复正常。
4. 打开 `utf16le.txt`，进入编辑改一个字保存：重新打开应仍正常（保存写回了 BOM）。
5. 打开 `utf8-one-bad-byte.txt`：中文主体正常，只有末尾一个替换字符。
6. 关闭再打开同一个文件：上次选的编码被记住（按文件路径记在浏览器本地存储里）。
