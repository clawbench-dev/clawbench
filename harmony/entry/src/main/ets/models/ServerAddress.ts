export interface ServerAddress {
  url: string;
  origin: string;
  protocol: string;
  host: string;
  port: string;
}

// ArkWeb serializes an IPv4 tail as two hexadecimal groups in location.origin.
// Use that spelling for the native server identity and the trusted bridge.
function embeddedIPv4Host(host: string): string {
  const literal = host.slice(1, -1);
  const split = literal.lastIndexOf(':');
  const octets = literal.slice(split + 1).split('.');
  if (split < 0 || octets.length !== 4 ||
    !octets.every((part) => /^(0|[1-9][0-9]{0,2})$/.test(part) && Number(part) <= 255)) {
    throw new Error('无效的 IPv6 地址');
  }
  const high = Number(octets[0]) * 256 + Number(octets[1]);
  const low = Number(octets[2]) * 256 + Number(octets[3]);
  const parts = (literal.slice(0, split + 1) + high.toString(16) + ':' + low.toString(16)).split('::');
  const left = parts[0] ? parts[0].split(':') : [];
  const right = parts[1] ? parts[1].split(':') : [];
  const missing = 8 - left.length - right.length;
  if (parts.length > 2 || (parts.length === 1 ? missing !== 0 : missing < 1) ||
    !left.concat(right).every((part) => /^[0-9a-f]{1,4}$/.test(part))) {
    throw new Error('无效的 IPv6 地址');
  }
  const words = left.concat(new Array<string>(missing).fill('0'), right)
    .map((word) => parseInt(word, 16).toString(16));
  // Compress the longest run of two or more zero groups, taking the first tie.
  let start = -1;
  let length = 1;
  for (let i = 0; i < words.length; i++) {
    if (words[i] !== '0') continue;
    const first = i;
    while (i + 1 < words.length && words[i + 1] === '0') i++;
    if (i - first + 1 > length) {
      start = first;
      length = i - first + 1;
    }
  }
  return '[' + (start < 0 ? words.join(':') :
    words.slice(0, start).join(':') + '::' + words.slice(start + length).join(':')) + ']';
}

export function parseServerAddress(input: string): ServerAddress {
  let value = input.trim();
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(value)) {
    value = `https://${value}`;
  }
  const match = /^(https?):\/\/(\[[0-9a-f:.]+\]|[a-z0-9.-]+)(?::([0-9]+))?\/?$/i.exec(value);
  if (!match || match[2].length === 0) {
    throw new Error('请输入 HTTP 或 HTTPS 服务器地址，不含路径、账号或查询参数');
  }
  const protocol = match[1].toLowerCase();
  const portNumber = match[3] ? Number(match[3]) : (protocol === 'https' ? 443 : 80);
  if (!Number.isInteger(portNumber) || portNumber < 1 || portNumber > 65535) {
    throw new Error('端口必须在 1 到 65535 之间');
  }
  const isDefault = (protocol === 'https' && portNumber === 443) || (protocol === 'http' && portNumber === 80);
  let host = match[2].toLowerCase();
  if (host.startsWith('[') && host.includes('.')) {
    host = embeddedIPv4Host(host);
  }
  const port = isDefault ? '' : String(portNumber);
  const origin = `${protocol}://${host}${port ? ':' + port : ''}`;
  return { url: origin, origin, protocol, host, port };
}

export function isTrustedAppUrl(candidate: string, origin: string): boolean {
  if (!origin || !candidate.startsWith(origin + '/')) {
    return false;
  }
  const path = candidate.slice(origin.length).split(/[?#]/)[0];
  return path === '/' || path === '/login';
}

export function compatibleProtocol(app: string, protocol: number): boolean {
  return app === 'clawbench' && protocol === 1;
}
