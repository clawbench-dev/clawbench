// File type detection
export interface FileType {
    exts: string[]
    lang: string
    label: string
    color: string
    isMarkdown: boolean
    isHtml?: boolean
    isImage?: boolean
    isPdf?: boolean
    isAudio?: boolean
    isVideo?: boolean
    isOffice?: boolean
    isExcalidraw?: boolean
    /** draw.io diagram (.drawio) — rendered by the on-demand downloaded editor. */
    isDrawio?: boolean
    /** Delimited text (CSV/TSV) — rendered as a data table, not raw text. */
    isTable?: boolean
    /** Archive container (zip / rar / 7z / tar.*) — rendered as an entry browser. */
    isArchive?: boolean
}

/** The full registry. Exported so the quick-preview drift guard can assert
 *  every registered type has a preview kind (see filePreviewKind.ts). */
export const FILE_TYPES: FileType[] = [
    { exts: ['cmakelists.txt'], lang: 'cmake', label: 'CMake', color: '#064f8c', isMarkdown: false },
    { exts: ['dockerfile', '.dockerfile', '.dockerignore'], lang: 'dockerfile', label: 'Docker', color: '#384d54', isMarkdown: false },
    { exts: ['makefile', 'gnumakefile', '.makefile', '.mak'], lang: 'makefile', label: 'Make', color: '#6d8086', isMarkdown: false },
    { exts: ['.md', '.markdown', '.mdx', '.mdc'], lang: 'markdown', label: 'MD', color: '#4a90d9', isMarkdown: true },
    { exts: ['.json', '.jsonc', '.json5', '.webmanifest'], lang: 'json', label: 'JSON', color: '#e0a030', isMarkdown: false },
    { exts: ['.zip', '.rar', '.7z', '.tar', '.tar.gz', '.tgz', '.tar.bz2', '.tbz2', '.tbz', '.tar.xz', '.txz'], lang: 'plaintext', label: 'ARC', color: '#8b8b8b', isMarkdown: false, isArchive: true },
    // `.ipynb` stays plaintext. The file is a JSON notebook container, but every
    // tool that renders its contents (NotebookEdit's cell diff) shows the CELL
    // SOURCE, so neither `json` nor `python` is right for the file as a whole —
    // and highlighting the diff as Python colours numbers inside the cell code.
    { exts: ['.ipynb'], lang: 'plaintext', label: 'IPYNB', color: '#da5b0b', isMarkdown: false },
    { exts: ['.yaml', '.yml'], lang: 'yaml', label: 'YAML', color: '#cb6f1e', isMarkdown: false },
    { exts: ['.toml'], lang: 'toml', label: 'TOML', color: '#9c4122', isMarkdown: false },
    { exts: ['.xml', '.plist', '.xsd', '.xsl', '.xslt', '.rss', '.atom'], lang: 'xml', label: 'XML', color: '#e44d26', isMarkdown: false },
    { exts: ['.ini', '.conf', '.cfg'], lang: 'ini', label: 'INI', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.properties'], lang: 'properties', label: 'Props', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.csv', '.tsv'], lang: 'plaintext', label: 'CSV', color: '#237f4a', isMarkdown: false, isTable: true },
    // Meeting transcripts are SubRip; rendering them as Markdown merged every
    // cue into one paragraph, so they stay plain text with their own badge.
    { exts: ['.srt'], lang: 'plaintext', label: 'SRT', color: '#7a5af8', isMarkdown: false },
    { exts: ['.go', '.mod', '.sum'], lang: 'go', label: 'Go', color: '#00acd7', isMarkdown: false },
    { exts: ['.py', '.pyi', '.pyw'], lang: 'python', label: 'PY', color: '#3572a5', isMarkdown: false },
    { exts: ['.rs'], lang: 'rust', label: 'RS', color: '#ce412b', isMarkdown: false },
    { exts: ['.js', '.mjs', '.cjs', '.jsx'], lang: 'javascript', label: 'JS', color: '#f7df1e', isMarkdown: false },
    { exts: ['.ts', '.tsx', '.mts', '.cts'], lang: 'typescript', label: 'TS', color: '#3178c6', isMarkdown: false },
    { exts: ['.java'], lang: 'java', label: 'Java', color: '#b07219', isMarkdown: false },
    { exts: ['.cs', '.csx'], lang: 'csharp', label: 'C#', color: '#68217a', isMarkdown: false },
    { exts: ['.rb', '.rake', '.gemspec'], lang: 'ruby', label: 'RB', color: '#cc342d', isMarkdown: false },
    { exts: ['.php', '.phtml'], lang: 'php', label: 'PHP', color: '#4f5d95', isMarkdown: false },
    { exts: ['.swift'], lang: 'swift', label: 'Swift', color: '#f05138', isMarkdown: false },
    { exts: ['.kt', '.kts'], lang: 'kotlin', label: 'Kotlin', color: '#7f52ff', isMarkdown: false },
    { exts: ['.scala', '.sc'], lang: 'scala', label: 'Scala', color: '#dc322f', isMarkdown: false },
    { exts: ['.c', '.h'], lang: 'c', label: 'C', color: '#555555', isMarkdown: false },
    { exts: ['.cpp', '.hpp', '.cc', '.cxx', '.hh', '.hxx', '.ino'], lang: 'cpp', label: 'C++', color: '#f34b7d', isMarkdown: false },
    { exts: ['.m', '.mm'], lang: 'objectivec', label: 'ObjC', color: '#438eff', isMarkdown: false },
    { exts: ['.dart'], lang: 'dart', label: 'Dart', color: '#00b4ab', isMarkdown: false },
    { exts: ['.lua'], lang: 'lua', label: 'Lua', color: '#000080', isMarkdown: false },
    { exts: ['.r'], lang: 'r', label: 'R', color: '#198ce7', isMarkdown: false },
    { exts: ['.pl', '.pm'], lang: 'perl', label: 'Perl', color: '#cc99cc', isMarkdown: false },
    { exts: ['.sh', '.bash', '.zsh', '.fish', '.ksh', '.ash', '.command'], lang: 'bash', label: 'SH', color: '#89e051', isMarkdown: false },
    { exts: ['.ps1', '.psm1', '.psd1'], lang: 'powershell', label: 'PS', color: '#012456', isMarkdown: false },
    { exts: ['.sql'], lang: 'sql', label: 'SQL', color: '#e38c00', isMarkdown: false },
    { exts: ['.groovy', '.gvy'], lang: 'groovy', label: 'Groovy', color: '#4298b8', isMarkdown: false },
    { exts: ['.gradle'], lang: 'gradle', label: 'Gradle', color: '#02303a', isMarkdown: false },
    { exts: ['.clj', '.cljs', '.cljc', '.edn'], lang: 'clojure', label: 'Clojure', color: '#db5855', isMarkdown: false },
    { exts: ['.hs', '.lhs'], lang: 'haskell', label: 'Haskell', color: '#5e5086', isMarkdown: false },
    { exts: ['.ml', '.mli'], lang: 'ocaml', label: 'OCaml', color: '#ef7a08', isMarkdown: false },
    { exts: ['.fs', '.fsi', '.fsx'], lang: 'fsharp', label: 'F#', color: '#b845fc', isMarkdown: false },
    { exts: ['.ex', '.exs'], lang: 'elixir', label: 'Elixir', color: '#6e4a7e', isMarkdown: false },
    { exts: ['.erl', '.hrl'], lang: 'erlang', label: 'Erlang', color: '#b83998', isMarkdown: false },
    { exts: ['.elm'], lang: 'elm', label: 'Elm', color: '#60b5cc', isMarkdown: false },
    { exts: ['.scm', '.ss', '.rkt'], lang: 'scheme', label: 'Scheme', color: '#1e4aec', isMarkdown: false },
    { exts: ['.lisp', '.lsp', '.el'], lang: 'lisp', label: 'Lisp', color: '#3fb68b', isMarkdown: false },
    { exts: ['.jl'], lang: 'julia', label: 'Julia', color: '#a270ba', isMarkdown: false },
    { exts: ['.nim'], lang: 'nim', label: 'Nim', color: '#ffc200', isMarkdown: false },
    { exts: ['.cr'], lang: 'crystal', label: 'Crystal', color: '#000100', isMarkdown: false },
    { exts: ['.d'], lang: 'd', label: 'D', color: '#ba595e', isMarkdown: false },
    { exts: ['.vala'], lang: 'vala', label: 'Vala', color: '#a56de2', isMarkdown: false },
    { exts: ['.hx'], lang: 'haxe', label: 'Haxe', color: '#df7900', isMarkdown: false },
    { exts: ['.coffee', '.litcoffee'], lang: 'coffeescript', label: 'Coffee', color: '#244776', isMarkdown: false },
    { exts: ['.pas', '.dpr'], lang: 'delphi', label: 'Pascal', color: '#e3f171', isMarkdown: false },
    { exts: ['.cob', '.cbl', '.cpy'], lang: 'cobol', label: 'COBOL', color: '#4f6b8a', isMarkdown: false },
    { exts: ['.f', '.f90', '.f95', '.f03', '.f08', '.for'], lang: 'fortran', label: 'Fortran', color: '#4d41b1', isMarkdown: false },
    { exts: ['.tcl', '.tk'], lang: 'tcl', label: 'Tcl', color: '#e4cc98', isMarkdown: false },
    { exts: ['.awk'], lang: 'awk', label: 'AWK', color: '#c30e9b', isMarkdown: false },
    { exts: ['.sas'], lang: 'sas', label: 'SAS', color: '#b34936', isMarkdown: false },
    { exts: ['.do', '.ado'], lang: 'stata', label: 'Stata', color: '#1a5f91', isMarkdown: false },
    { exts: ['.stan'], lang: 'stan', label: 'Stan', color: '#b2011d', isMarkdown: false },
    { exts: ['.prolog'], lang: 'prolog', label: 'Prolog', color: '#74283c', isMarkdown: false },
    { exts: ['.st'], lang: 'smalltalk', label: 'Smalltalk', color: '#596706', isMarkdown: false },
    { exts: ['.adb', '.ads', '.ada'], lang: 'ada', label: 'Ada', color: '#02f88c', isMarkdown: false },
    { exts: ['.graphql', '.gql'], lang: 'graphql', label: 'GraphQL', color: '#e10098', isMarkdown: false },
    { exts: ['.html', '.htm', '.xhtml'], lang: 'xml', label: 'HTML', color: '#e44d26', isMarkdown: false, isHtml: true },
    { exts: ['.css'], lang: 'css', label: 'CSS', color: '#563d7c', isMarkdown: false },
    { exts: ['.scss'], lang: 'scss', label: 'SCSS', color: '#c6538c', isMarkdown: false },
    { exts: ['.sass'], lang: 'sass', label: 'Sass', color: '#a53b70', isMarkdown: false },
    { exts: ['.less'], lang: 'less', label: 'Less', color: '#1d365d', isMarkdown: false },
    { exts: ['.styl'], lang: 'stylus', label: 'Stylus', color: '#6d8086', isMarkdown: false },
    { exts: ['.vue'], lang: 'vue', label: 'Vue', color: '#41b883', isMarkdown: false },
    { exts: ['.svelte'], lang: 'xml', label: 'Svelte', color: '#ff3e00', isMarkdown: false },
    { exts: ['.liquid'], lang: 'liquid', label: 'Liquid', color: '#5c7fd4', isMarkdown: false },
    { exts: ['.angular'], lang: 'angular', label: 'NG', color: '#dd0031', isMarkdown: false },
    { exts: ['.hbs', '.handlebars', '.mustache'], lang: 'handlebars', label: 'HBS', color: '#f7931e', isMarkdown: false },
    { exts: ['.twig'], lang: 'twig', label: 'Twig', color: '#c1d026', isMarkdown: false },
    { exts: ['.erb'], lang: 'erb', label: 'ERB', color: '#701516', isMarkdown: false },
    { exts: ['.haml'], lang: 'haml', label: 'Haml', color: '#ece2a9', isMarkdown: false },
    { exts: ['.pug', '.jade'], lang: 'pug', label: 'Pug', color: '#a86454', isMarkdown: false },
    { exts: ['.vm'], lang: 'velocity', label: 'Velocity', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.wat', '.wast'], lang: 'wast', label: 'Wasm', color: '#654ff0', isMarkdown: false },
    { exts: ['.proto'], lang: 'protobuf', label: 'Proto', color: '#4285f4', isMarkdown: false },
    { exts: ['.thrift'], lang: 'thrift', label: 'Thrift', color: '#d12127', isMarkdown: false },
    { exts: ['.capnp'], lang: 'capnproto', label: 'CapnProto', color: '#c42727', isMarkdown: false },
    { exts: ['.nginx'], lang: 'nginx', label: 'Nginx', color: '#009639', isMarkdown: false },
    { exts: ['.nix'], lang: 'nix', label: 'Nix', color: '#7e7eff', isMarkdown: false },
    { exts: ['.cmake'], lang: 'cmake', label: 'CMake', color: '#064f8c', isMarkdown: false },
    { exts: ['.pp'], lang: 'puppet', label: 'Puppet', color: '#302b6d', isMarkdown: false },
    { exts: ['.nsi', '.nsh'], lang: 'nsis', label: 'NSIS', color: '#1f6feb', isMarkdown: false },
    { exts: ['.http', '.rest'], lang: 'http', label: 'HTTP', color: '#005c9c', isMarkdown: false },
    { exts: ['.feature'], lang: 'gherkin', label: 'Gherkin', color: '#5b2063', isMarkdown: false },
    { exts: ['.cypher', '.cql'], lang: 'cypher', label: 'Cypher', color: '#34c0eb', isMarkdown: false },
    { exts: ['.ttl'], lang: 'turtle', label: 'Turtle', color: '#0c4a6e', isMarkdown: false },
    { exts: ['.rq'], lang: 'sparql', label: 'SPARQL', color: '#0c4597', isMarkdown: false },
    { exts: ['.dtd'], lang: 'dtd', label: 'DTD', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.zone'], lang: 'dns', label: 'DNS', color: '#8b8b8b', isMarkdown: false },
    // Terraform / HCL: highlight.js has no HCL grammar, so these fall back to
    // plain text. They are still listed so the file gets the TF label and the
    // correct colour instead of being treated as an unknown type.
    { exts: ['.tf', '.tfvars'], lang: 'plaintext', label: 'TF', color: '#7b42bc', isMarkdown: false },
    { exts: ['.hcl'], lang: 'plaintext', label: 'HCL', color: '#844fba', isMarkdown: false },
    { exts: ['.v', '.sv', '.svh', '.vh'], lang: 'verilog', label: 'Verilog', color: '#b2b7f8', isMarkdown: false },
    { exts: ['.vhd', '.vhdl'], lang: 'vhdl', label: 'VHDL', color: '#adb2cb', isMarkdown: false },
    { exts: ['.glsl', '.vert', '.frag', '.geom', '.tesc', '.tese', '.comp'], lang: 'glsl', label: 'GLSL', color: '#5686a5', isMarkdown: false },
    { exts: ['.scad'], lang: 'openscad', label: 'OpenSCAD', color: '#e5cd45', isMarkdown: false },
    { exts: ['.gcode'], lang: 'gcode', label: 'G-code', color: '#d08b20', isMarkdown: false },
    { exts: ['.asm', '.nasm', '.s'], lang: 'x86asm', label: 'ASM', color: '#6d8086', isMarkdown: false },
    { exts: ['.ll'], lang: 'llvm', label: 'LLVM', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.tex', '.sty', '.cls', '.dtx', '.ins'], lang: 'latex', label: 'LaTeX', color: '#3d6118', isMarkdown: false },
    { exts: ['.adoc', '.asciidoc'], lang: 'asciidoc', label: 'AsciiDoc', color: '#73a0c5', isMarkdown: false },
    { exts: ['.rst'], lang: 'plaintext', label: 'RST', color: '#141414', isMarkdown: false },
    { exts: ['.textile'], lang: 'textile', label: 'Textile', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.tiddlywiki', '.tid'], lang: 'tiddlywiki', label: 'Tiddly', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.mediawiki', '.wiki'], lang: 'plaintext', label: 'Wiki', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.gitignore', '.gitattributes', '.gitconfig', '.gitmodules', '.editorconfig', '.ignore', '.npmignore', '.eslintignore', '.prettierignore'], lang: 'plaintext', label: 'Config', color: '#6d8086', isMarkdown: false },
    { exts: ['.env', '.env.example', '.env.local', '.envrc'], lang: 'bash', label: 'ENV', color: '#ecd53f', isMarkdown: false },
    { exts: ['.txt', '.text', '.log'], lang: 'plaintext', label: 'TXT', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.diff', '.patch'], lang: 'diff', label: 'Diff', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.regex', '.regexp'], lang: 'regex', label: 'Regex', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.pem', '.crt', '.key', '.pub', '.cer'], lang: 'plaintext', label: 'Cert', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.vim', '.vimrc'], lang: 'vim', label: 'Vim', color: '#199f4b', isMarkdown: false },
    { exts: ['.ebnf'], lang: 'ebnf', label: 'EBNF', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.idl'], lang: 'idl', label: 'IDL', color: '#a3522f', isMarkdown: false },
    { exts: ['.xq', '.xquery', '.xqy'], lang: 'xquery', label: 'XQuery', color: '#5232e7', isMarkdown: false },
    { exts: ['.moon'], lang: 'moonscript', label: 'Moon', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.pde'], lang: 'processing', label: 'PDE', color: '#0096d8', isMarkdown: false },
    { exts: ['.qml'], lang: 'qml', label: 'QML', color: '#44a51c', isMarkdown: false },
    { exts: ['.re', '.rei'], lang: 'reasonml', label: 'Reason', color: '#ff5847', isMarkdown: false },
    { exts: ['.sml'], lang: 'sml', label: 'SML', color: '#dc566d', isMarkdown: false },
    { exts: ['.ahk', '.ahkl'], lang: 'autohotkey', label: 'AHK', color: '#6594b9', isMarkdown: false },
    { exts: ['.au3'], lang: 'autoit', label: 'AutoIt', color: '#1c3552', isMarkdown: false },
    { exts: ['.applescript', '.scpt'], lang: 'applescript', label: 'AS', color: '#101f1f', isMarkdown: false },
    { exts: ['.gml'], lang: 'gml', label: 'GML', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.zep'], lang: 'zephir', label: 'Zephir', color: '#118f9e', isMarkdown: false },
    { exts: ['.ldif'], lang: 'ldif', label: 'LDIF', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.lsl'], lang: 'lsl', label: 'LSL', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.mel'], lang: 'mel', label: 'MEL', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.rsl'], lang: 'rsl', label: 'RSL', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.sci', '.sce'], lang: 'scilab', label: 'Scilab', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.smali'], lang: 'smali', label: 'Smali', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.sqf'], lang: 'sqf', label: 'SQF', color: '#3f3f3f', isMarkdown: false },
    { exts: ['.wren'], lang: 'wren', label: 'Wren', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.hy'], lang: 'hy', label: 'Hy', color: '#7790b2', isMarkdown: false },
    { exts: ['.mizar'], lang: 'mizar', label: 'Mizar', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.oxygene'], lang: 'oxygene', label: 'Oxygene', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.rsc'], lang: 'routeros', label: 'RouterOS', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.roboconf'], lang: 'roboconf', label: 'Roboconf', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.subunit'], lang: 'subunit', label: 'Subunit', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.yacas'], lang: 'yacas', label: 'Yacas', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.z80'], lang: 'z80', label: 'Z80', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.vb'], lang: 'vbnet', label: 'VB', color: '#945db7', isMarkdown: false },
    { exts: ['.vbs'], lang: 'vbscript', label: 'VBS', color: '#945db7', isMarkdown: false },
    { exts: ['.bas'], lang: 'basic', label: 'BASIC', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.bnf'], lang: 'bnf', label: 'BNF', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.abnf'], lang: 'abnf', label: 'ABNF', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.xpp'], lang: 'axapta', label: 'X++', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.ceylon'], lang: 'ceylon', label: 'Ceylon', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.icl', '.dcl'], lang: 'clean', label: 'Clean', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.coq'], lang: 'coq', label: 'Coq', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.crm'], lang: 'crmsh', label: 'crmsh', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.csp'], lang: 'csp', label: 'CSP', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.dts', '.dtsi'], lang: 'dts', label: 'DTS', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.ecl'], lang: 'ecl', label: 'ECL', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.factor'], lang: 'factor', label: 'Factor', color: '#636746', isMarkdown: false },
    { exts: ['.flix'], lang: 'flix', label: 'Flix', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.irpf90'], lang: 'irpf90', label: 'IRPF90', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.isbl'], lang: 'isbl', label: 'ISBL', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.jcl'], lang: 'jboss-cli', label: 'JBoss', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.wl', '.nb'], lang: 'mathematica', label: 'Math', color: '#dd1100', isMarkdown: false },
    { exts: ['.mumps'], lang: 'mumps', label: 'MUMPS', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.n1ql'], lang: 'n1ql', label: 'N1QL', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.oz'], lang: 'oz', label: 'Oz', color: '#fab738', isMarkdown: false },
    { exts: ['.pegjs', '.peggy'], lang: 'pegjs', label: 'PEG', color: '#234d6b', isMarkdown: false },
    { exts: ['.pig'], lang: 'pig', label: 'Pig', color: '#fcd7de', isMarkdown: false },
    { exts: ['.pgsql'], lang: 'pgsql', label: 'PL/pgSQL', color: '#336790', isMarkdown: false },
    { exts: ['.pony'], lang: 'pony', label: 'Pony', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.sieve'], lang: 'sieve', label: 'Sieve', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.stp'], lang: 'step21', label: 'STEP', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.troff', '.roff', '.man'], lang: 'troff', label: 'Troff', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.ttcn'], lang: 'ttcn', label: 'TTCN', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.ttcn3'], lang: 'ttcn', label: 'TTCN', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.webidl'], lang: 'webidl', label: 'WebIDL', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.1c'], lang: '1c', label: '1C', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.bsl'], lang: '1c', label: '1C', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.accesslog'], lang: 'accesslog', label: 'Log', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.htaccess'], lang: 'apache', label: 'Apache', color: '#d12127', isMarkdown: false },
    { exts: ['.arcade'], lang: 'arcade', label: 'Arcade', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.armasm'], lang: 'armasm', label: 'ARM', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.avrasm'], lang: 'avrasm', label: 'AVR', color: '#8b8b8b', isMarkdown: false },
    { exts: ['.bat', '.cmd'], lang: 'dos', label: 'Batch', color: '#c1f12e', isMarkdown: false },
    { exts: ['.xlsb'], lang: 'excel', label: 'Excel', color: '#217346', isMarkdown: false },
    { exts: ['.png'], lang: 'image', label: 'PNG', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.jpg', '.jpeg'], lang: 'image', label: 'JPG', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.gif'], lang: 'image', label: 'GIF', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.webp'], lang: 'image', label: 'WEBP', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.svg'], lang: 'image', label: 'SVG', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.bmp'], lang: 'image', label: 'BMP', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.ico'], lang: 'image', label: 'ICO', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.tiff', '.tif'], lang: 'image', label: 'TIFF', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.avif'], lang: 'image', label: 'AVIF', color: '#a855f7', isMarkdown: false, isImage: true },
    { exts: ['.pdf'], lang: 'pdf', label: 'PDF', color: '#e53e3e', isMarkdown: false, isPdf: true },
    { exts: ['.mp3'], lang: 'audio', label: 'MP3', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.wav'], lang: 'audio', label: 'WAV', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.ogg'], lang: 'audio', label: 'OGG', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.m4a'], lang: 'audio', label: 'M4A', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.aac'], lang: 'audio', label: 'AAC', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.flac'], lang: 'audio', label: 'FLAC', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.wma'], lang: 'audio', label: 'WMA', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.opus'], lang: 'audio', label: 'OPUS', color: '#22c55e', isMarkdown: false, isAudio: true },
    { exts: ['.mp4'], lang: 'video', label: 'MP4', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.mkv'], lang: 'video', label: 'MKV', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.avi'], lang: 'video', label: 'AVI', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.mov'], lang: 'video', label: 'MOV', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.webm'], lang: 'video', label: 'WEBM', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.flv'], lang: 'video', label: 'FLV', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.wmv'], lang: 'video', label: 'WMV', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.m4v'], lang: 'video', label: 'M4V', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.3gp'], lang: 'video', label: '3GP', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.m3u8'], lang: 'video', label: 'M3U8', color: '#ef4444', isMarkdown: false, isVideo: true },
    { exts: ['.docx'], lang: 'docx', label: 'DOCX', color: '#2b5797', isMarkdown: false, isOffice: true },
    { exts: ['.xlsx'], lang: 'xlsx', label: 'XLSX', color: '#217346', isMarkdown: false, isOffice: true },
    { exts: ['.pptx'], lang: 'pptx', label: 'PPTX', color: '#d24726', isMarkdown: false, isOffice: true },
    { exts: ['.xls'], lang: 'xls', label: 'XLS', color: '#217346', isMarkdown: false, isOffice: true },
    { exts: ['.excalidraw', '.xdraw'], lang: 'plaintext', label: 'DRAW', color: '#6965db', isMarkdown: false, isExcalidraw: true },
    // draw.io. The editor is not bundled (the official webapp is ~118MB), so
    // this only routes the file to the viewer that downloads it on first use.
    { exts: ['.drawio'], lang: 'xml', label: 'DRAWIO', color: '#f08705', isMarkdown: false, isDrawio: true },
]
export function getFileType(name: string): FileType {
    const lower = name.toLowerCase()
    for (const ft of FILE_TYPES) {
        for (const ext of ft.exts) {
            if (lower.endsWith(ext)) return ft
        }
    }
    return { exts: [], lang: 'plaintext', label: 'TXT', color: '#8b8b8b', isMarkdown: false }
}

export function formatFileSize(bytes: number): string {
    if (bytes < 1024) return bytes + ' B'
    if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB'
    if (bytes < 1024 * 1024 * 1024) return (bytes / (1024 * 1024)).toFixed(1) + ' MB'
    return (bytes / (1024 * 1024 * 1024)).toFixed(1) + ' GB'
}

/** Format a transfer rate, e.g. "1.2 MB/s". */
export function formatByteRate(bytesPerSecond: number): string {
    if (!Number.isFinite(bytesPerSecond) || bytesPerSecond < 1) return '0 B/s'
    if (bytesPerSecond < 1024) return Math.round(bytesPerSecond) + ' B/s'
    if (bytesPerSecond < 1024 * 1024) return (bytesPerSecond / 1024).toFixed(1) + ' KB/s'
    if (bytesPerSecond < 1024 * 1024 * 1024) return (bytesPerSecond / (1024 * 1024)).toFixed(1) + ' MB/s'
    return (bytesPerSecond / (1024 * 1024 * 1024)).toFixed(1) + ' GB/s'
}
