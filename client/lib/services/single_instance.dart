import 'dart:async';
import 'dart:io';

/// Single instance guard (R6.5): the first process owns a loopback socket; a
/// second one pings it to restore the window and exits.
class SingleInstance {
  static const port = 47821;
  static ServerSocket? _server;

  static Future<bool> acquire({required void Function() onShow}) async {
    try {
      _server = await ServerSocket.bind(InternetAddress.loopbackIPv4, port);
    } on SocketException {
      try {
        final s = await Socket.connect(InternetAddress.loopbackIPv4, port,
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
}
