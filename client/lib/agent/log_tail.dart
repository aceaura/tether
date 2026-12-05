import 'dart:async';
import 'dart:convert';
import 'dart:io';

/// Tails a growing file as lines.
///
/// The elevated agent cannot hand its output back through a pipe, so its
/// wrapper redirects stdout+stderr into a file that this reads incrementally.
/// Bytes are only decoded up to the last newline, so a multi-byte character
/// split across two reads is not mangled.
class LogTail {
  LogTail(this.path, {this.interval = const Duration(milliseconds: 200)});

  final String path;
  final Duration interval;
  final _out = StreamController<String>.broadcast();
  final List<int> _pending = [];
  Timer? _timer;
  int _pos = 0;

  Stream<String> get lines => _out.stream;

  void start() {
    _timer?.cancel();
    _timer = Timer.periodic(interval, (_) => pump());
  }

  void pump() {
    if (_out.isClosed) return;
    final f = File(path);
    if (!f.existsSync()) return;
    final len = f.lengthSync();
    if (len < _pos) {
      // The wrapper truncates the file when it opens the redirect.
      _pos = 0;
      _pending.clear();
    }
    if (len == _pos) return;
    final raf = f.openSync();
    raf.setPositionSync(_pos);
    final chunk = raf.readSync(len - _pos);
    raf.closeSync();
    _pos = len;
    _pending.addAll(chunk);
    final nl = _pending.lastIndexOf(0x0A);
    if (nl < 0) return;
    final text = utf8.decode(_pending.sublist(0, nl + 1), allowMalformed: true);
    _pending.removeRange(0, nl + 1);
    for (final line in const LineSplitter().convert(text)) {
      _out.add(line);
    }
  }

  Future<void> dispose() async {
    _timer?.cancel();
    _timer = null;
    await _out.close();
  }
}
