const relayDefine = String.fromEnvironment('TETHER_RELAY');

/// Relay address grammar shared by both roles: `wss://…`, `ws://…` or the
/// `tether1:<region>:<apiId>` token.
String? validateRelay(String s) {
  final t = s.trim();
  if (t.isEmpty) return 'relay 地址不能为空';
  if (t.startsWith('tether1:')) {
    final rest = t.substring(8);
    final i = rest.indexOf(':');
    if (i <= 0 || i == rest.length - 1) return '格式应为 tether1:<region>:<apiId>';
    return null;
  }
  if (t.startsWith('wss://') || t.startsWith('ws://')) return null;
  return '应为 wss://… 或 tether1:<region>:<apiId>';
}
