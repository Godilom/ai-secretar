import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../features/auth/logout_flow.dart';
import '../l10n.dart';
import '../live.dart';
import '../models.dart';
import '../notifications.dart';
import '../ui.dart';
import 'calendar_screen.dart';
import 'email_screen.dart';

enum MailCategory { waiting, all, drafts, urgent, sent, spam }

/// Входящие: категории, фильтр по аккаунту, поиск, индикаторы ИИ-анализа и живая лента.
class EmailsScreen extends StatefulWidget {
  const EmailsScreen({
    super.key,
    required this.api,
    required this.login,
    required this.onLogout,
    this.onForceLocalLogout,
    this.settings,
    this.accounts = const [],
    this.live,
    this.isActive = true,
    this.requestedCategory,
    this.categoryNonce = 0,
    this.onWaitingChanged,
    this.onCountsChanged,
    this.onOpenCalendar,
    this.onOpenAccounts,
    this.onOpenSettings,
  });

  final ApiClient api;
  final String login;
  final Future<String?> Function() onLogout;
  final Future<void> Function()? onForceLocalLogout;
  final UserSettings? settings;
  final List<MailAccount> accounts;
  final LiveUpdates? live;
  final bool isActive;
  final MailCategory? requestedCategory;
  final int categoryNonce;
  final void Function(int waitingCount)? onWaitingChanged;
  final void Function({
    required int waiting,
    required int urgent,
    required int drafts,
  })?
  onCountsChanged;
  final VoidCallback? onOpenCalendar;
  final VoidCallback? onOpenAccounts;
  final VoidCallback? onOpenSettings;

  @override
  State<EmailsScreen> createState() => _EmailsScreenState();
}

class _EmailsScreenState extends State<EmailsScreen> {
  final _search = TextEditingController();
  List<Email> _emails = [];
  EmailCounts? _serverCounts;
  String _nextCursor = '';
  bool _hasMore = false;
  bool _loadingMore = false;
  bool _serverPage = false;
  MailCategory _category = MailCategory.waiting;
  int? _accountFilter;
  bool _loading = true;
  bool _loggingOut = false;
  String? _error;
  Timer? _timer;
  Timer? _reloadSoon;

  late final LiveUpdates _ownedLive = LiveUpdates(
    widget.api,
    login: widget.login,
  );
  LiveUpdates get _live => widget.live ?? _ownedLive;
  StreamSubscription<AppEvent>? _events;
  late final AppLifecycleListener _lifecycle;
  bool _foreground = true;
  int? _openedUid;

  final _notifications = SystemNotifications.instance;

  @override
  void initState() {
    super.initState();
    _load();
    _timer = Timer.periodic(const Duration(seconds: 60), (_) {
      if (widget.isActive) _load();
    });
    _events = _live.stream.listen(_onEvent);
    if (widget.live == null) {
      _ownedLive.start();
    }

    _lifecycle = AppLifecycleListener(
      onStateChange: (s) {
        final was = _foreground;
        _foreground = s == AppLifecycleState.resumed;
        if (_foreground && !was && widget.isActive) _load();
      },
    );

    _notifications.onTap = _openUid;
    if (widget.live == null) {
      _notifications.init().then((_) {
        if (mounted) setState(() {});
      });
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    _reloadSoon?.cancel();
    _events?.cancel();
    if (widget.live == null) {
      _ownedLive.dispose();
    }
    _lifecycle.dispose();
    _notifications.onTap = null;
    _search.dispose();
    super.dispose();
  }

  S get _s => S.fromLanguage(widget.settings?.language);

  void _onEvent(AppEvent e) {
    _reloadSoon?.cancel();
    _reloadSoon = Timer(const Duration(milliseconds: 300), _load);

    if (e.text.isEmpty) return;
    if (!_foreground) {
      if (e.important) _notifications.show(e);
      return;
    }
    if (e.uid == _openedUid) return;
    final messenger = ScaffoldMessenger.of(context);
    messenger.hideCurrentSnackBar();
    messenger.showSnackBar(
      SnackBar(
        content: Text(
          [e.text, if (e.subject.isNotEmpty) '«${e.subject}»'].join('\n'),
        ),
        duration: const Duration(seconds: 5),
        action: e.uid == 0 || _openedUid != null
            ? null
            : SnackBarAction(
                label: _s.t('Открыть', 'Open'),
                onPressed: () => _openUid(e.uid),
              ),
      ),
    );
  }

  @override
  void didUpdateWidget(covariant EmailsScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    var shouldReload = false;
    if (widget.requestedCategory != null &&
        widget.categoryNonce != oldWidget.categoryNonce &&
        _category != widget.requestedCategory) {
      _category = widget.requestedCategory!;
      _nextCursor = '';
      _hasMore = false;
      shouldReload = true;
    }
    if (oldWidget.accounts != widget.accounts) {
      if (_accountFilter != null &&
          !widget.accounts.any((a) => a.id == _accountFilter)) {
        _accountFilter = null;
      }
      shouldReload = true;
    }
    if (!oldWidget.isActive && widget.isActive) {
      shouldReload = true;
    }
    if (shouldReload) _load();
  }

  int _request = 0;
  void _searchChanged(String value) {
    setState(() {
      _request++;
      _nextCursor = '';
      _hasMore = false;
      _loadingMore = false;
    });
    _reloadSoon?.cancel();
    _reloadSoon = Timer(const Duration(milliseconds: 250), _load);
  }

  String get _categoryParam => switch (_category) {
    MailCategory.waiting => 'waiting',
    MailCategory.all => 'all',
    MailCategory.drafts => 'drafts',
    MailCategory.urgent => 'urgent',
    MailCategory.sent => 'sent',
    MailCategory.spam => 'spam',
  };

  void _selectCategory(MailCategory next) {
    if (_category == next) return;
    setState(() {
      _category = next;
      _nextCursor = '';
      _hasMore = false;
    });
    _load();
  }

  Future<void> _load() async {
    if (!mounted) return;
    final request = ++_request;
    _loadingMore = false;
    _hasMore = false;
    _nextCursor = '';
    try {
      final page = await widget.api.emailPage(
        limit: 40,
        category: _categoryParam,
        accountId: _accountFilter,
        query: _search.text.trim(),
      );
      final counts =
          page.counts ??
          await widget.api.emailCounts(accountId: _accountFilter);
      if (!mounted || request != _request) return;
      final waiting =
          counts?.waiting ?? page.items.where((e) => e.needsDecision).length;
      final urgent =
          counts?.urgent ??
          page.items.where((e) => e.isUrgent && e.status != 'spam').length;
      final drafts =
          counts?.drafts ?? page.items.where((e) => e.hasDraft).length;
      widget.onWaitingChanged?.call(waiting);
      widget.onCountsChanged?.call(
        waiting: waiting,
        urgent: urgent,
        drafts: drafts,
      );
      setState(() {
        _emails = page.items;
        _serverPage = page.counts != null;
        _serverCounts = counts;
        _nextCursor = page.nextCursor;
        _hasMore = page.hasMore;
        _error = null;
      });
    } on ApiException catch (e) {
      if (mounted && request == _request) setState(() => _error = e.message);
    } finally {
      if (mounted && request == _request) setState(() => _loading = false);
    }
  }

  Future<void> _loadMore() async {
    if (_loadingMore || !_hasMore || _nextCursor.isEmpty || !mounted) return;
    final request = _request;
    setState(() => _loadingMore = true);
    try {
      final page = await widget.api.emailPage(
        limit: 40,
        category: _categoryParam,
        accountId: _accountFilter,
        query: _search.text.trim(),
        cursor: _nextCursor,
      );
      if (!mounted || request != _request) return;
      final seen = <int>{for (final e in _emails) e.uid};
      final merged = [..._emails];
      for (final item in page.items) {
        if (seen.add(item.uid)) merged.add(item);
      }
      setState(() {
        _emails = merged;
        _serverCounts = page.counts ?? _serverCounts;
        _nextCursor = page.nextCursor;
        _hasMore = page.hasMore;
        _error = null;
      });
    } on ApiException catch (e) {
      if (mounted && request == _request) setState(() => _error = e.message);
    } finally {
      if (mounted && request == _request) setState(() => _loadingMore = false);
    }
  }

  String _accountLabel(int accountId) {
    if (accountId <= 0) return '';
    for (final a in widget.accounts) {
      if (a.id == accountId) return a.label;
    }
    return '';
  }

  void _open(Email e) => _openUid(e.uid);

  Future<void> _openUid(int uid) async {
    if (!mounted) return;
    final nav = Navigator.of(context);
    nav.popUntil((r) => r.isFirst);
    _openedUid = uid;
    await nav.push(
      MaterialPageRoute(
        builder: (_) => EmailScreen(
          api: widget.api,
          uid: uid,
          login: widget.login,
          live: _live,
          settings: widget.settings,
          accounts: widget.accounts,
        ),
      ),
    );
    if (_openedUid == uid) _openedUid = null;
    _load();
  }

  Future<void> _confirmLogout() async {
    if (_loggingOut) return;
    _loggingOut = true;
    try {
      await confirmAndLogout(
        context: context,
        s: _s,
        login: widget.login,
        onLogout: widget.onLogout,
        onForceLocalLogout: widget.onForceLocalLogout,
      );
    } finally {
      _loggingOut = false;
    }
  }

  // Compatibility for older servers returning an unfiltered array.
  List<Email> get _shown {
    final q = _search.text.trim().toLowerCase();
    return _emails.where((e) {
      if (_accountFilter != null && e.accountId != _accountFilter) return false;
      final catMatch = switch (_category) {
        MailCategory.waiting => e.needsDecision || e.busy,
        MailCategory.all => true,
        MailCategory.drafts => const {
          'drafting',
          'draft_ready',
          'draft_failed',
        }.contains(e.status),
        MailCategory.urgent => e.isUrgent && e.status != 'spam',
        MailCategory.sent => const {
          'sent',
          'sending',
          'send_unknown',
        }.contains(e.status),
        MailCategory.spam => e.status == 'spam',
      };
      if (!catMatch) return false;
      if (q.isEmpty) return true;
      return e.subject.toLowerCase().contains(q) ||
          e.from.toLowerCase().contains(q) ||
          e.body.toLowerCase().contains(q);
    }).toList();
  }

  @override
  Widget build(BuildContext context) {
    final waiting =
        _serverCounts?.waiting ?? _emails.where((e) => e.needsDecision).length;
    final drafts =
        _serverCounts?.drafts ?? _emails.where((e) => e.hasDraft).length;
    final urgent = _serverCounts?.urgent ?? 0;
    final shown = _serverCounts != null && _serverPage ? _emails : _shown;
    final activeAccounts = widget.accounts.where((a) => !a.archived).toList();
    final hasRail = MediaQuery.sizeOf(context).width >= AppBreakpoints.medium;

    return Scaffold(
      appBar: AppBar(
        title: Text(_s.inboxTitle),
        actions: [
          if (activeAccounts.length > 1)
            PopupMenuButton<int?>(
              tooltip: _s.t('Фильтр по аккаунту', 'Filter by account'),
              icon: Icon(
                _accountFilter == null
                    ? Icons.filter_list
                    : Icons.filter_list_alt,
                color: _accountFilter == null
                    ? null
                    : Theme.of(context).colorScheme.primary,
              ),
              onSelected: (v) {
                setState(() => _accountFilter = v);
                _load();
              },
              itemBuilder: (_) => [
                PopupMenuItem<int?>(
                  value: null,
                  child: Text(_s.t('Все аккаунты', 'All accounts')),
                ),
                for (final acc in activeAccounts)
                  PopupMenuItem<int?>(value: acc.id, child: Text(acc.label)),
              ],
            ),
          if (_notifications.needsPermission)
            IconButton(
              tooltip: _s.t('Включить уведомления', 'Enable notifications'),
              icon: const Icon(Icons.notifications_active_outlined),
              onPressed: () async {
                await _notifications.askPermission();
                if (mounted) setState(() {});
              },
            ),
          if (widget.onOpenCalendar == null)
            IconButton(
              tooltip: _s.navCalendar,
              icon: const Icon(Icons.calendar_month_outlined),
              onPressed: () => Navigator.of(context).push(
                MaterialPageRoute(
                  builder: (_) => CalendarScreen(
                    api: widget.api,
                    settings: widget.settings,
                    live: _live,
                  ),
                ),
              ),
            ),
          if (!hasRail)
            IconButton(
              tooltip: '${_s.logout} (${widget.login})',
              icon: const Icon(Icons.logout),
              onPressed: _confirmLogout,
            ),
          const SizedBox(width: 4),
        ],
      ),
      body: CenteredContent(
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
              child: TextField(
                controller: _search,
                onChanged: _searchChanged,
                decoration: InputDecoration(
                  hintText: _s.t('Поиск по письмам', 'Search emails'),
                  prefixIcon: const Icon(Icons.search, size: 20),
                  isDense: true,
                  suffixIcon: _search.text.isEmpty
                      ? null
                      : IconButton(
                          tooltip: _s.t('Очистить', 'Clear'),
                          icon: const Icon(Icons.close, size: 18),
                          onPressed: () {
                            _search.clear();
                            _searchChanged('');
                          },
                        ),
                ),
              ),
            ),
            SizedBox(
              height: 44,
              child: ListView(
                scrollDirection: Axis.horizontal,
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
                children: [
                  ChoiceChip(
                    label: Text('${_s.t("Ждут решения", "Waiting")} ($waiting)'),
                    selected: _category == MailCategory.waiting,
                    onSelected: (_) => _selectCategory(MailCategory.waiting),
                  ),
                  const SizedBox(width: 8),
                  ChoiceChip(
                    label: Text(
                      _serverCounts != null
                          ? '${_s.t("Все", "All")} (${_serverCounts!.all})'
                          : _s.t('Все', 'All'),
                    ),
                    selected: _category == MailCategory.all,
                    onSelected: (_) => _selectCategory(MailCategory.all),
                  ),
                  const SizedBox(width: 8),
                  ChoiceChip(
                    label: Text(
                      drafts > 0
                          ? '${_s.t("Черновики", "Drafts")} ($drafts)'
                          : _s.t('Черновики', 'Drafts'),
                    ),
                    selected: _category == MailCategory.drafts,
                    onSelected: (_) => _selectCategory(MailCategory.drafts),
                  ),
                  const SizedBox(width: 8),
                  ChoiceChip(
                    label: Text(
                      urgent > 0
                          ? '${_s.t("Срочные", "Urgent")} ($urgent)'
                          : _s.t('Срочные', 'Urgent'),
                    ),
                    selected: _category == MailCategory.urgent,
                    onSelected: (_) => _selectCategory(MailCategory.urgent),
                  ),
                  const SizedBox(width: 8),
                  ChoiceChip(
                    label: Text(_s.t('Отправленные', 'Sent')),
                    selected: _category == MailCategory.sent,
                    onSelected: (_) => _selectCategory(MailCategory.sent),
                  ),
                  const SizedBox(width: 8),
                  ChoiceChip(
                    label: Text(_s.t('Спам', 'Spam')),
                    selected: _category == MailCategory.spam,
                    onSelected: (_) => _selectCategory(MailCategory.spam),
                  ),
                ],
              ),
            ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                child: InlineAlert(
                  message: _error!,
                  actionLabel: _s.retry,
                  onAction: _load,
                ),
              ),
            Expanded(
              child: _loading
                  ? const SkeletonList()
                  : RefreshIndicator(
                      onRefresh: _load,
                      child: shown.isEmpty
                          ? ListView(children: [_empty()])
                          : ListView.separated(
                              padding: const EdgeInsets.fromLTRB(16, 4, 16, 24),
                              itemCount: shown.length + (_hasMore ? 1 : 0),
                              separatorBuilder: (_, _) =>
                                  const SizedBox(height: 8),
                              itemBuilder: (_, i) {
                                if (i == shown.length) {
                                  return Center(
                                    child: Padding(
                                      padding: const EdgeInsets.symmetric(
                                        vertical: 8,
                                      ),
                                      child: OutlinedButton.icon(
                                        onPressed: _loadingMore
                                            ? null
                                            : _loadMore,
                                        icon: _loadingMore
                                            ? const SizedBox(
                                                width: 14,
                                                height: 14,
                                                child:
                                                    CircularProgressIndicator(
                                                      strokeWidth: 2,
                                                    ),
                                              )
                                            : const Icon(Icons.expand_more),
                                        label: Text(
                                          _s.t('Загрузить ещё', 'Load more'),
                                        ),
                                      ),
                                    ),
                                  );
                                }
                                return _EmailCard(
                                  email: shown[i],
                                  accountLabel: activeAccounts.length > 1
                                      ? _accountLabel(shown[i].accountId)
                                      : '',
                                  isEn: _s.isEn,
                                  onTap: () => _open(shown[i]),
                                );
                              },
                            ),
                    ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _empty() {
    if (_search.text.trim().isNotEmpty) {
      return EmptyState(
        icon: Icons.search_off,
        title: _s.t('Ничего не нашлось', 'No matching emails'),
        subtitle: _s.t('Попробуйте другой запрос', 'Try a different query'),
        action: TextButton(
          onPressed: () {
            _search.clear();
            _searchChanged('');
          },
          child: Text(_s.t('Сбросить поиск', 'Clear search')),
        ),
      );
    }
    if (_category == MailCategory.waiting) {
      return EmptyState(
        icon: Icons.task_alt,
        title: _s.t('Ничего не висит, всё разобрано', 'All caught up'),
        subtitle: _s.t(
          'Новые письма появятся здесь сами',
          'Incoming emails will appear here automatically',
        ),
        action: Wrap(
          spacing: 8,
          runSpacing: 8,
          alignment: WrapAlignment.center,
          children: [
            if (_emails.isEmpty &&
                widget.onOpenAccounts != null &&
                widget.accounts.isEmpty)
              FilledButton.tonalIcon(
                onPressed: widget.onOpenAccounts,
                icon: const Icon(Icons.add, size: 18),
                label: Text(
                  _s.t('Подключить почтовый аккаунт', 'Connect mail account'),
                ),
              ),
            if (_emails.isNotEmpty || (_serverCounts?.all ?? 0) > 0)
              TextButton(
                onPressed: () => _selectCategory(MailCategory.all),
                child: Text(_s.t('Показать все письма', 'Show all emails')),
              ),
            if (widget.onOpenSettings != null && widget.accounts.isEmpty)
              OutlinedButton.icon(
                onPressed: widget.onOpenSettings,
                icon: const Icon(Icons.settings_outlined, size: 18),
                label: Text(_s.navSettings),
              ),
          ],
        ),
      );
    }
    return EmptyState(
      icon: Icons.inbox_outlined,
      title: _s.t('Писем пока нет', 'No emails yet'),
      subtitle: _s.t(
        'Как только секретарь прочитает почту, они будут здесь',
        'Synced emails from your connected accounts will appear here',
      ),
    );
  }
}

class _EmailCard extends StatelessWidget {
  const _EmailCard({
    required this.email,
    required this.accountLabel,
    required this.isEn,
    required this.onTap,
  });

  final Email email;
  final String accountLabel;
  final bool isEn;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final s = theme.colorScheme;
    final e = email;
    final unread = e.needsDecision;
    final preview = e.body.replaceAll(RegExp(r'\s+'), ' ').trim();

    return Card(
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.all(14),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              SenderAvatar(from: e.from, suspicious: e.suspicious),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        Expanded(
                          child: Text(
                            senderName(e.from),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: theme.textTheme.titleSmall?.copyWith(
                              fontWeight: unread
                                  ? FontWeight.w700
                                  : FontWeight.w500,
                            ),
                          ),
                        ),
                        const SizedBox(width: 8),
                        Text(
                          shortDate(e.receivedAt, isEn: isEn),
                          style: theme.textTheme.bodySmall?.copyWith(
                            color: s.onSurfaceVariant,
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 2),
                    Text(
                      e.subject.isEmpty
                          ? (isEn ? '(no subject)' : '(без темы)')
                          : e.subject,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: theme.textTheme.bodyMedium?.copyWith(
                        fontWeight: unread
                            ? FontWeight.w600
                            : FontWeight.normal,
                      ),
                    ),
                    if (preview.isNotEmpty) ...[
                      const SizedBox(height: 2),
                      Text(
                        preview,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.bodySmall?.copyWith(
                          color: s.onSurfaceVariant,
                        ),
                      ),
                    ],
                    const SizedBox(height: 8),
                    Wrap(
                      spacing: 6,
                      runSpacing: 4,
                      crossAxisAlignment: WrapCrossAlignment.center,
                      children: [
                        StatusPill(e.status, isEn: isEn),
                        if (e.isUrgent) UrgentPill(isEn: isEn),
                        if (e.analysisStatus == 'pending')
                          Pill(
                            label: isEn ? 'AI analyzing…' : 'Анализ ИИ…',
                            bg: s.secondaryContainer,
                            fg: s.onSecondaryContainer,
                          ),
                        if (e.meetingStart.isNotEmpty)
                          Pill(
                            label: isEn ? 'Meeting' : 'Встреча',
                            bg: s.primaryContainer.withValues(alpha: 0.7),
                            fg: s.onPrimaryContainer,
                            leading: Icon(
                              Icons.event,
                              size: 11,
                              color: s.onPrimaryContainer,
                            ),
                          ),
                        if (e.attachmentCount > 0)
                          Pill(
                            label: '${e.attachmentCount}',
                            bg: s.surfaceContainerHighest,
                            fg: s.onSurfaceVariant,
                            leading: Icon(
                              Icons.attach_file,
                              size: 11,
                              color: s.onSurfaceVariant,
                            ),
                          ),
                        if (e.calendarStatus == 'unknown')
                          Pill(
                            label: isEn ? 'Calendar?' : 'Календарь?',
                            bg: statusColors(context, 'error').$1,
                            fg: statusColors(context, 'error').$2,
                          ),
                        if (accountLabel.isNotEmpty)
                          Pill(
                            label: accountLabel,
                            bg: s.surfaceContainerHighest,
                            fg: s.onSurfaceVariant,
                          ),
                      ],
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
