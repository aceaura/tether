import 'dart:math' as math;

class _Item {
  _Item(this.anchor, this.text);
  final int anchor;
  final String text;
}

class _KeySpan {
  _KeySpan(this.key, this.start, this.end, this.released);
  final String key;
  final int start;
  final int end;
  final bool released;
}

class _Cluster {
  _Cluster(this.keys, this.start, this.end);
  final List<_KeySpan> keys;
  final int start;
  int end;
}

class _Press {
  _Press(this.index, this.pos);
  final int index;
  final String? pos;
}

class _Quoted {
  _Quoted(this.value, this.omitted);
  final String value;
  final int omitted;
}

/// 把审计汇总行（`N events: ` 之后的部分）渲染成人类可读的键鼠明细：
/// 组合键合并成一次「按键 a+b」，点击带上最近一次移动的坐标，
/// 文本只显示审计里留下的首行预览与省略字数。
String renderInputDetail(String body) {
  final parts = _splitParts(body);
  final items = <_Item>[];
  final spans = <_KeySpan>[];
  final openKeys = <String, int>{};
  final openButtons = <String, _Press>{};
  String? lastPos;

  for (var i = 0; i < parts.length; i++) {
    final p = parts[i];
    if (p.startsWith('key ')) {
      final f = p.split(' ');
      if (f.length >= 3) {
        if (f[2] == 'down') {
          openKeys[f[1]] = i;
        } else if (f[2] == 'up') {
          final start = openKeys.remove(f[1]);
          if (start != null) {
            spans.add(_KeySpan(f[1], start, i, true));
          } else {
            items.add(_Item(i, '松开 ${f[1]}'));
          }
        }
      }
      continue;
    }
    if (p.startsWith('move ')) {
      lastPos = p.substring(5);
      items.add(_Item(i, '鼠标移动到 ($lastPos)'));
      continue;
    }
    if (p.startsWith('mouse ')) {
      final f = p.split(' ');
      if (f.length >= 3) {
        final button = _buttonName(f[1]);
        if (f[2] == 'down') {
          openButtons[f[1]] = _Press(i, lastPos);
        } else if (f[2] == 'up') {
          final press = openButtons.remove(f[1]);
          if (press != null) {
            items.add(_Item(press.index, '鼠标$button点击${_at(press.pos)}'));
          } else {
            items.add(_Item(i, '鼠标$button抬起${_at(lastPos)}'));
          }
        }
      }
      continue;
    }
    if (p.startsWith('wheel ')) {
      items.add(_Item(i, _wheel(p.substring(6))));
      continue;
    }
    if (p.startsWith('text ')) {
      items.add(_Item(i, _text(p.substring(5))));
      continue;
    }
    items.add(_Item(i, p));
  }

  for (final e in openKeys.entries) {
    spans.add(_KeySpan(e.key, e.value, parts.length, false));
  }
  for (final e in openButtons.entries) {
    items.add(_Item(e.value.index, '鼠标${_buttonName(e.key)}按下${_at(e.value.pos)}'));
  }

  spans.sort((a, b) => a.start.compareTo(b.start));
  final clusters = <_Cluster>[];
  for (final s in spans) {
    if (clusters.isNotEmpty && s.start <= clusters.last.end) {
      clusters.last.keys.add(s);
      clusters.last.end = math.max(clusters.last.end, s.end);
    } else {
      clusters.add(_Cluster([s], s.start, s.end));
    }
  }
  for (final c in clusters) {
    final names = c.keys.map((k) => k.key).join('+');
    final released = c.keys.every((k) => k.released);
    items.add(_Item(c.start, released ? '按键 $names' : '按住 $names'));
  }

  items.sort((a, b) => a.anchor.compareTo(b.anchor));
  return items.map((e) => e.text).join('；');
}

String _buttonName(String b) => switch (b) {
      'left' => '左键',
      'right' => '右键',
      'middle' => '中键',
      _ => b,
    };

/// 按 `; ` 切片段，但引号内的分号属于 text 预览本身，不能切开。
List<String> _splitParts(String body) {
  final parts = <String>[];
  final cur = StringBuffer();
  var quoted = false;
  for (var i = 0; i < body.length; i++) {
    final c = body[i];
    if (quoted && c == r'\' && i + 1 < body.length) {
      cur.write(c);
      cur.write(body[++i]);
      continue;
    }
    if (c == '"') {
      quoted = !quoted;
      cur.write(c);
      continue;
    }
    if (!quoted && c == ';' && i + 1 < body.length && body[i + 1] == ' ') {
      parts.add(cur.toString());
      cur.clear();
      i++;
      continue;
    }
    cur.write(c);
  }
  parts.add(cur.toString());
  return parts.map((p) => p.trim()).where((p) => p.isNotEmpty).toList();
}

String _at(String? pos) => pos == null ? '（当前光标处）' : '（$pos）';

String _wheel(String arg) {
  final f = arg.split(',');
  final dy = f.isNotEmpty ? f[0] : '0';
  final dx = f.length > 1 ? f[1] : '0';
  return dx == '0' ? '滚轮 垂直$dy' : '滚轮 垂直$dy 水平$dx';
}

String _text(String arg) {
  final quoted = _parseQuoted(arg);
  if (quoted == null) {
    final legacy = RegExp(r'^<(\d+) runes>$').firstMatch(arg.trim());
    if (legacy != null) return '输入文本（${legacy.group(1)} 字符，原文未记录）';
    return '输入文本 $arg';
  }
  final head = quoted.value.isEmpty ? '输入文本（首行为空）' : '输入文本「${quoted.value}」';
  return quoted.omitted > 0 ? '$head +${quoted.omitted} 字符' : head;
}

/// 解析 Go `%q` 引号串与其后的 ` +N 字符` 省略计数（旧 agent 写 ` +N runes`）。
_Quoted? _parseQuoted(String s) {
  final t = s.trimLeft();
  if (!t.startsWith('"')) return null;
  final out = StringBuffer();
  var i = 1;
  while (i < t.length) {
    final c = t[i];
    if (c == r'\') {
      if (i + 1 >= t.length) return null;
      final n = t[i + 1];
      switch (n) {
        case 'n':
          out.write('\n');
          i += 2;
        case 'r':
          out.write('\r');
          i += 2;
        case 't':
          out.write('\t');
          i += 2;
        case r'\':
          out.write(r'\');
          i += 2;
        case '"':
          out.write('"');
          i += 2;
        case 'x':
          if (i + 3 >= t.length) return null;
          out.write(String.fromCharCode(int.parse(t.substring(i + 2, i + 4), radix: 16)));
          i += 4;
        case 'u':
          if (i + 5 >= t.length) return null;
          out.write(String.fromCharCode(int.parse(t.substring(i + 2, i + 6), radix: 16)));
          i += 6;
        default:
          out.write(n);
          i += 2;
      }
      continue;
    }
    if (c == '"') {
      final rest = t.substring(i + 1).trim();
      final m = RegExp(r'^\+(\d+) (?:字符|runes)$').firstMatch(rest);
      return _Quoted(out.toString(), m == null ? 0 : int.parse(m.group(1)!));
    }
    out.write(c);
    i++;
  }
  return null;
}
