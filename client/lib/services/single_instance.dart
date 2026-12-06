import 'dart:async';
import 'dart:io';

const _homeDefine = String.fromEnvironment('TETHER_HOME');

/// Single instance guard (R6.5): the first process owns a loopback socket; a
/// second one pings it to restore the window and exits.
///
/// 端口按 `TETHER_HOME` 派生（D-01）：未设置或空串时保持历史固定端口 [port]，
/// 以便新版仍能探测到旧版本已在运行的实例；设置了 `TETHER_HOME` 时派生出一个
/// 稳定端口，让不同 home（隔离数据根）下的桌面端可以并存运行。
class SingleInstance {
  /// 历史固定端口：`TETHER_HOME` 未设置时必须原样使用（向后兼容旧版本）。
  static const port = 47821;

  /// 派生端口的跨度：结果落在 `port + 1 .. port + derivedSpan`，永不等于 [port]。
  static const derivedSpan = 1000;

  static ServerSocket? _server;

  /// 解析 `TETHER_HOME`：dart-define 优先，其次进程环境；空串视为未设置。
  static String? homeFrom({
    String define = _homeDefine,
    Map<String, String>? environment,
  }) {
    if (define.isNotEmpty) return define;
    final env = (environment ?? Platform.environment)['TETHER_HOME'];
    if (env != null && env.isNotEmpty) return env;
    return null;
  }

  /// 由 home 派生端口：未设置 / 空串 → [port]；否则 FNV-1a 32 位哈希映射到
  /// [port] 之上的一段窄区间（`port + 1 .. port + derivedSpan`）。
  static int portForHome(String? home) {
    if (home == null || home.isEmpty) return port;
    return port + 1 + (_fnv1a32(home) % derivedSpan);
  }

  /// 当前进程实际使用的端口。
  static int get currentPort => portForHome(homeFrom());

  static Future<bool> acquire({required void Function() onShow}) async {
    final p = currentPort;
    try {
      _server = await ServerSocket.bind(InternetAddress.loopbackIPv4, p);
    } on SocketException {
      try {
        final s = await Socket.connect(InternetAddress.loopbackIPv4, p,
            timeout: const Duration(seconds: 2));
        s.write('SHOW\n');
        await s.flush();
        await s.close();
      } on SocketException {
        // primary is unreachable; start anyway rather than silently exiting
        return true;
      }
      return false;
    }
    _server!.listen((sock) {
      sock.listen((data) {
        if (String.fromCharCodes(data).contains('SHOW')) onShow();
      }, onError: (_) {});
      sock.done.then((_) {}, onError: (_) {});
    });
    return true;
  }

  /// FNV-1a 32 位哈希，按 UTF-16LE 字节序喂入，跨平台结果一致。
  static int _fnv1a32(String s) {
    const mask = 0xffffffff;
    const prime = 0x01000193;
    var h = 0x811c9dc5;
    for (final unit in s.codeUnits) {
      h = ((h ^ (unit & 0xff)) * prime) & mask;
      h = ((h ^ ((unit >> 8) & 0xff)) * prime) & mask;
    }
    return h;
  }
}
