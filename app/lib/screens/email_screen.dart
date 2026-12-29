import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../api.dart';
import '../attachment_save.dart'
    if (dart.library.js_interop) '../attachment_save_web.dart';
import '../draft_store.dart';
import '../l10n.dart';
import '../live.dart';
import '../models.dart';
import '../ui.dart';

/// Детальный экран письма: отправитель, используемый аккаунт, статус ИИ-анализа,
/// извлечённая встреча, редактор черновика с локальным автосохранением и контролем версий,
/// подтверждение отправки и восстановление send_unknown.
class EmailScreen extends StatefulWidget {
  const EmailScreen({
    super.key,
    required this.api,
    required this.uid,
    this.login = '',
    this.live,
    this.settings,
    this.accounts = const [],
  });

  final ApiClient api;
  final int uid;
  final String login;
  final LiveUpdates? live;
  final UserSettings? settings;
  final List<MailAccount> accounts;

  @override
  State<EmailScreen> createState() => _EmailScreenState();
}

class _EmailScreenState extends State<EmailScreen> {
  final _draft = TextEditingController();
  Email? _email;
  String? _error;
  bool _working = false;
  bool _showManualDraft = false;
  bool _restoredLocalDraft = false;
  Timer? _poll;
  bool _applying = false;
  int? _editRevision;
  int _loadSeq = 0;
  late final String _server = widget.api.storageScope;
  StreamSubscription<AppEvent>? _events;

  @override
  void initState() {
    super.initState();
    _draft.addListener(_onDraftChanged);
    _load();
    _events = widget.live?.stream.listen((e) {
      if (e.uid == widget.uid || e.type == 'resync') _load();
    });
  }

  @override
  void dispose() {
    _poll?.cancel();
    _events?.cancel();
    _draft.removeListener(_onDraftChanged);
    _draft.dispose();
    super.dispose();
  }

  S get _s => S.fromLanguage(widget.settings?.language);

  void _onDraftChanged() {
    if (_email == null || _applying) return;
    // Persist immediately, including reverts, before the route can be popped.
    if (_draftEdited) {
      _editRevision ??= _email!.revision;
      unawaited(
        DraftStore.save(
          _server,
          widget.login,
          widget.uid,
          _draft.text,
          accountId: _email!.accountId,
          revision: _editRevision,
        ).catchError((Object error) {
          if (mounted) {
            _toast(
              _s.t(
                'Не удалось сохранить правки на устройстве',
                'Failed to save local edits',
              ),
            );
          }
        }),
      );
    } else {
      _editRevision = null;
      unawaited(DraftStore.clear(_server, widget.login, widget.uid));
    }
    if (mounted) setState(() {});
  }

  Future<void> _load() async {
    final seq = ++_loadSeq;
    try {
      final fetched = await widget.api.email(widget.uid);
      if (!mounted || seq != _loadSeq) return;
      String? localDraft;
      if (_email == null && widget.login.isNotEmpty) {
        localDraft = await DraftStore.load(
          _server,
          widget.login,
          widget.uid,
          accountId: fetched.accountId,
        );
      }
      if (localDraft == null && _email == null && mounted && seq == _loadSeq) {
        final legacy = await DraftStore.legacyDraft(
          widget.api.baseUrl,
          widget.login,
          fetched.uid,
          fetched.accountId,
        );
        if (legacy != null &&
            mounted &&
            seq == _loadSeq &&
            await _ask(
              _s.t('Восстановить старый черновик?', 'Recover previous draft?'),
              _s.t(
                'Подтвердите, что это тот же сервер, ящик и письмо. Старые данные не содержат идентификатор экземпляра.',
                'Confirm this is the same server, mailbox and message. Older drafts lack an instance ID.',
              ),
              _s.t('Восстановить', 'Recover'),
            ) &&
            mounted &&
            seq == _loadSeq) {
          await DraftStore.recoverLegacy(
            widget.api.baseUrl,
            _server,
            widget.login,
            fetched.uid,
            fetched.accountId,
            legacy,
          );
          localDraft = legacy;
        }
      }
      if (localDraft != null && _email == null && seq == _loadSeq) {
        _editRevision =
            await DraftStore.revision(_server, widget.login, fetched.uid) ??
            fetched.revision;
      }
      if (!mounted || seq != _loadSeq) return;
      _apply(fetched, restoredLocalDraft: localDraft);
    } on ApiException catch (e) {
      if (mounted && seq == _loadSeq) setState(() => _error = e.message);
    } catch (_) {
      if (mounted && seq == _loadSeq) {
        setState(
          () => _error = _s.t(
            "Не удалось прочитать защищённый черновик",
            "Could not read protected draft",
          ),
        );
      }
    }
  }

  void _apply(
    Email e, {
    bool replaceDraft = false,
    String? restoredLocalDraft,
  }) {
    if (!mounted || (_email != null && e.revision < _email!.revision)) return;
    final preserveDraft =
        !replaceDraft &&
        _draftEdited &&
        (e.status == 'draft_ready' || e.status == 'pending');
    final before = _email?.status;
    final draftChanged = e.draft != _email?.draft;

    final result = switch ((before, e.status)) {
      ('sending', 'sent') => _s.t('Ответ отправлен', 'Reply sent'),
      ('sending', 'send_unknown') => _s.t(
        'Исход отправки неизвестен — проверь почту перед повтором',
        'Send outcome unknown — check Sent folder before retrying',
      ),
      ('sending', 'draft_ready') => _s.t(
        'Не удалось отправить — попробуй ещё раз',
        'Failed to send — please try again',
      ),
      ('drafting', 'draft_failed') => _s.t(
        'Черновик не получился — можно повторить',
        'Draft generation failed — you can retry',
      ),
      _ => null,
    };
    if (result != null) _toast(result);

    setState(() {
      _email = e;
      _error = null;
      if (e.status == 'sent' || e.status == 'sending') {
        _showManualDraft = false;
      }
    });

    _applying = true;
    if (restoredLocalDraft != null &&
        restoredLocalDraft.trim().isNotEmpty &&
        restoredLocalDraft.trim() != e.draft.trim() &&
        const {'pending', 'draft_ready', 'draft_failed'}.contains(e.status)) {
      _draft.text = restoredLocalDraft;
      setState(() {
        _showManualDraft = true;
        _restoredLocalDraft = true;
      });
    } else if (replaceDraft || (draftChanged && !preserveDraft)) {
      _draft.text = e.draft;
      if (!preserveDraft) _editRevision = null;
      _restoredLocalDraft = false;
    }

    _applying = false;
    _poll?.cancel();
    if (e.busy) {
      _poll = Timer(const Duration(seconds: 2), _load);
    }
  }

  void _toast(String text) {
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(text)));
  }

  Future<bool> _run(Future<Email> Function() call) async {
    if (_working) return false;
    setState(() => _working = true);
    try {
      _apply(await call());
      return true;
    } on ApiException catch (e) {
      if (mounted) {
        _toast(e.message);
        _load();
      }
      return false;
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  void _act(String action) => _run(() => widget.api.action(widget.uid, action));

  bool get _draftEdited =>
      _email != null && _draft.text.trim() != _email!.draft.trim();

  MailAccount? _findAccount(int accountId) {
    if (accountId <= 0) return null;
    for (final a in widget.accounts) {
      if (a.id == accountId) return a;
    }
    return null;
  }

  Future<bool> _ask(String title, String text, String yes) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(title),
        content: SingleChildScrollView(child: Text(text)),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(_s.cancel),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(yes),
          ),
        ],
      ),
    );
    return ok == true;
  }

  Future<bool> _confirmDraftRevision(Email current) async {
    if (_editRevision == null || _editRevision == current.revision) return true;
    final approved = await _ask(
      _s.t('Черновик изменён на сервере', 'Draft changed on server'),
      '${_s.t('Текущий текст на сервере:', 'Current server draft:')}\n\n${current.draft}',
      _s.t('Использовать мои правки', 'Use my edits'),
    );
    if (!mounted || !approved) return false;
    _editRevision = current.revision;
    return true;
  }

  Future<void> _saveDraftOnly() async {
    if (_working) return;
    final e = _email;
    if (e == null || _draft.text.trim().isEmpty) return;
    if (!await _confirmDraftRevision(e) || !mounted) return;
    setState(() => _working = true);
    try {
      final saved = await widget.api.editDraft(
        e.uid,
        _draft.text,
        expectedRevision: _editRevision ?? e.revision,
      );
      await DraftStore.clear(_server, widget.login, e.uid);
      _apply(saved, replaceDraft: true);
      if (mounted) _toast(_s.t('Черновик сохранён', 'Draft saved'));
    } on ApiException catch (err) {
      if (mounted) {
        _toast(err.message);
        _load();
      }
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _send() async {
    if (_working || _email == null) return;
    final e = _email!;
    if (_draftEdited && !await _confirmDraftRevision(e)) return;
    if (!mounted) return;
    setState(() => _working = true);
    MailPreview preview;
    try {
      if (_draftEdited) {
        final saved = await widget.api.editDraft(
          e.uid,
          _draft.text,
          expectedRevision: _editRevision ?? e.revision,
        );
        await DraftStore.clear(_server, widget.login, e.uid);
        _apply(saved, replaceDraft: true);
      }
      if (!mounted) return;
      preview = await widget.api.preview(e.uid);
    } on ApiException catch (err) {
      if (mounted) {
        _toast(err.message);
        _load();
      }
      return;
    } finally {
      if (mounted) setState(() => _working = false);
    }
    if (!mounted) return;
    if (preview.previewToken.isEmpty) {
      _toast(
        _s.t(
          'Сервер не вернул токен предпросмотра',
          'Server did not return a preview token',
        ),
      );
      return;
    }

    final details = [
      if (preview.from.isNotEmpty) '${_s.t("От", "From")}: ${preview.from}',
      '${_s.t("Кому", "To")}: ${preview.to}',
      if (preview.subject.isNotEmpty)
        '${_s.t("Тема", "Subject")}: ${preview.subject}',
      '',
      preview.draft,
    ].join('\n');

    final ok = await _ask(
      _s.t('Отправить ответ?', 'Send reply?'),
      details,
      _s.t('Отправить', 'Send'),
    );
    if (!ok || !mounted) return;

    final sent = await _run(() => widget.api.send(e.uid, preview.previewToken));
    if (sent) {
      await DraftStore.clear(_server, widget.login, e.uid);
    }
  }

  Future<void> _redraft() async {
    if (_working) return;
    if (_draftEdited &&
        !await _ask(
          _s.t('Переписать черновик?', 'Regenerate draft?'),
          _s.t(
            'Твои правки пропадут — агент напишет новый вариант.',
            'Your local edits will be replaced with a new AI draft.',
          ),
          _s.t('Переписать', 'Regenerate'),
        )) {
      return;
    }
    if (!mounted) return;
    if (await _run(() => widget.api.action(widget.uid, 'redraft')) && mounted) {
      await DraftStore.clear(_server, widget.login, widget.uid);
    }
  }

  Future<void> _addToCalendar() async {
    final ok = await _run(() => widget.api.action(widget.uid, 'calendar'));
    if (!mounted || !ok) return;
    final current = _email;
    if (current?.calendarStatus == 'unknown') {
      _toast(
        _s.t(
          'Исход записи в календарь не подтверждён — выполните сверку',
          'Calendar write outcome unconfirmed — please verify',
        ),
      );
      return;
    }
    if (current?.calendarEventId.isNotEmpty == true) {
      _toast(_s.t('Добавлено в календарь', 'Added to calendar'));
    } else {
      _toast(
        _s.t(
          'Запрос на добавление в календарь поставлен в очередь',
          'Calendar request queued',
        ),
      );
    }
  }

  String? _sentCheckNote;
  String? _calReconcileNote;

  Future<void> _checkSentFolder() async {
    if (_working || _email == null) return;
    final revision = _email!.revision;
    setState(() {
      _working = true;
      _sentCheckNote = null;
    });
    try {
      final res = await widget.api.checkSentReconcile(
        widget.uid,
        revision,
        apply: false,
      );
      if (!mounted) return;
      setState(() {
        _sentCheckNote = res.detail.isNotEmpty
            ? res.detail
            : (res.found
                  ? _s.t(
                      'Письмо найдено в папке «Отправленные». Можно безопасно подтвердить статус «Отправлено».',
                      'Message found in Sent folder. Safe to mark as Sent.',
                    )
                  : _s.t(
                      'Письмо не найдено в папке «Отправленные». Проверьте ящик перед повторной отправкой.',
                      'Not found in Sent folder. Verify mailbox before retrying.',
                    ));
      });
    } on ApiException catch (e) {
      if (mounted) _toast(e.message);
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _reconcileCalendar(String action, {bool apply = false}) async {
    if (_working || _email == null) return;
    final revision = _email!.revision;
    setState(() {
      _working = true;
      _calReconcileNote = null;
    });
    try {
      final res = await widget.api.reconcileCalendar(
        widget.uid,
        revision,
        action,
        apply: apply,
      );
      if (!mounted) return;
      if (res.message != null) {
        _apply(res.message!);
      }
      if (res.resolved) {
        _toast(
          action == 'confirm_absent'
              ? _s.t(
                  'Неопределённый статус календаря сброшен',
                  'Calendar status reset',
                )
              : _s.t(
                  'Событие календаря подтверждено',
                  'Calendar event confirmed',
                ),
        );
      } else {
        setState(() {
          _calReconcileNote = res.nextHint.isNotEmpty
              ? res.nextHint
              : (res.found
                    ? _s.t(
                        'Событие найдено в календаре',
                        'Event found in calendar',
                      )
                    : _s.t(
                        'Событие не найдено в Calendar MCP',
                        'Event not found in Calendar MCP',
                      ));
        });
      }
    } on ApiException catch (e) {
      if (mounted) _toast(e.message);
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _reconcile(String resolution) async {
    if (_working || _email == null) return;
    final revision = _email!.revision;
    final ok = await _ask(
      resolution == 'sent'
          ? _s.t('Подтвердить, что письмо ушло?', 'Mark as sent?')
          : _s.t('Вернуть к черновику?', 'Return to draft?'),
      resolution == 'sent'
          ? _s.t(
              'Выберите этот вариант, только если вы проверили папку «Отправленные» и письмо действительно отправлено.',
              'Only confirm this after verifying in your Sent folder that the message was delivered.',
            )
          : _s.t(
              'Письмо вернётся в статус «Черновик готов», и вы сможете отправить его заново.',
              'Message will return to Draft Ready so you can review and send again.',
            ),
      _s.t('Подтвердить', 'Confirm'),
    );
    if (!ok || !mounted) return;
    await _run(
      () => widget.api.reconcileMessage(widget.uid, resolution, revision),
    );
  }

  @override
  Widget build(BuildContext context) {
    final e = _email;
    return Scaffold(
      appBar: AppBar(
        title: Text(
          _s.t('Письмо', 'Message'),
          overflow: TextOverflow.ellipsis,
        ),
        actions: [
          if (e != null)
            IconButton(
              tooltip: _s.refresh,
              icon: const Icon(Icons.refresh, size: 20),
              onPressed: _working ? null : _load,
            ),
        ],
      ),
      body: e == null
          ? Center(
              child: _error != null
                  ? EmptyState(
                      icon: Icons.cloud_off,
                      title: _error!,
                      action: TextButton(
                        onPressed: _load,
                        child: Text(_s.retry),
                      ),
                    )
                  : const CircularProgressIndicator(),
            )
          : CenteredContent(
              child: ListView(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 28),
                children: [
                _header(e),
                if (e.suspicious) ...[
                  const SizedBox(height: 12),
                  _suspiciousBanner(e),
                ],
                if (e.status == 'send_unknown') ...[
                  const SizedBox(height: 12),
                  _sendUnknownBanner(),
                ],
                if (e.calendarStatus == 'unknown') ...[
                  const SizedBox(height: 12),
                  _calendarUnknownBanner(),
                ],
                const SizedBox(height: 12),
                SectionCard(
                  icon: Icons.mail_outline,
                  title: _s.t('Письмо', 'Message'),
                  child: SelectableText(
                    e.body.trim().isEmpty
                        ? _s.t('(пустое письмо)', '(empty message)')
                        : e.body.trim(),
                    style: Theme.of(context).textTheme.bodyLarge
                        ?.copyWith(height: 1.45),
                  ),
                ),
                if (e.attachments.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  _attachmentsCard(e.attachments),
                ],
                if (e.authResults != null &&
                    e.authResults!.source != 'none') ...[
                  const SizedBox(height: 12),
                  _authResultsCard(e.authResults!),
                ],
                if (e.suggestedAction.isNotEmpty ||
                    e.analysisStatus == 'pending' ||
                    e.analysisStatus == 'failed') ...[
                  const SizedBox(height: 12),
                  SectionCard(
                    icon: Icons.auto_awesome,
                    title: _s.t('Секретарь советует', 'AI Recommendation'),
                    trailing: Pill(
                      label: e.analysisStatus == 'pending'
                          ? _s.t('Анализ…', 'Analyzing…')
                          : (e.analysisStatus == 'failed'
                                ? _s.t('Ошибка ИИ', 'AI error')
                                : _s.t('Готово', 'Analyzed')),
                      bg: statusColors(
                        context,
                        e.analysisStatus == 'done'
                            ? 'ok'
                            : (e.analysisStatus == 'failed'
                                  ? 'error'
                                  : 'pending'),
                      ).$1,
                      fg: statusColors(
                        context,
                        e.analysisStatus == 'done'
                            ? 'ok'
                            : (e.analysisStatus == 'failed'
                                  ? 'error'
                                  : 'pending'),
                      ).$2,
                    ),
                    child: Text(
                      e.suggestedAction.isNotEmpty
                          ? e.suggestedAction
                          : _s.t(
                              'Письмо в очереди на локальный ИИ-анализ.',
                              'Message is queued for local AI analysis.',
                            ),
                    ),
                  ),
                ],
                if (e.calendarNote.isNotEmpty || e.meetingStart.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  _calendar(e),
                ],
                if (e.draft.isNotEmpty ||
                    e.status == 'draft_ready' ||
                    _showManualDraft) ...[
                  const SizedBox(height: 12),
                  _draftEditor(e),
                ],
              ],
            ),
          ),
      bottomNavigationBar: e == null ? null : _actions(e),
    );
  }

  Widget _header(Email e) {
    final theme = Theme.of(context);
    final s = theme.colorScheme;
    final account = _findAccount(e.accountId);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(
          e.subject.isEmpty ? _s.t('(без темы)', '(no subject)') : e.subject,
          style: theme.textTheme.headlineSmall?.copyWith(
            fontWeight: FontWeight.w700,
            letterSpacing: -0.3,
          ),
        ),
        const SizedBox(height: 8),
        Wrap(
          spacing: 6,
          runSpacing: 6,
          children: [
            StatusPill(e.status, isEn: _s.isEn),
            if (e.isUrgent) UrgentPill(isEn: _s.isEn),
            if (account != null)
              Pill(
                label: '${_s.t("Аккаунт", "Account")}: ${account.label}',
                bg: s.surfaceContainerHighest,
                fg: s.onSurfaceVariant,
                leading: Icon(
                  Icons.alternate_email,
                  size: 11,
                  color: s.onSurfaceVariant,
                ),
              ),
            Pill(
              label: 'v${e.revision}',
              bg: s.surfaceContainerHigh,
              fg: s.onSurfaceVariant,
            ),
          ],
        ),
        const SizedBox(height: 14),
        Row(
          children: [
            SenderAvatar(from: e.from, suspicious: e.suspicious, size: 40),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    senderName(e.from),
                    style: theme.textTheme.titleSmall?.copyWith(
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                  Text(
                    [
                      senderAddress(e.from),
                      if (e.receivedAt != null)
                        fullDate(e.receivedAt, isEn: _s.isEn),
                    ].join(' · '),
                    style: theme.textTheme.bodySmall?.copyWith(
                      color: s.onSurfaceVariant,
                    ),
                  ),
                ],
              ),
            ),
          ],
        ),
      ],
    );
  }

  Widget _sendUnknownBanner() {
    return SectionCard(
      icon: Icons.warning_amber_rounded,
      title: _s.t('Исход отправки не подтверждён', 'Send outcome uncertain'),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            _s.t(
              'Соединение прервалось после передачи письма на SMTP. Чтобы не отправить дубликат, повторная отправка заблокирована. Проверьте папку «Отправленные» и выберите фактический статус:',
              'Connection dropped after SMTP dispatch. Auto-retry is blocked to prevent duplicate mail. Check your Sent folder and confirm the actual state:',
            ),
          ),
          if (_sentCheckNote != null) ...[
            const SizedBox(height: 8),
            Text(
              _sentCheckNote!,
              style: Theme.of(context).textTheme.bodySmall
                  ?.copyWith(fontWeight: FontWeight.w600),
            ),
          ],
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              OutlinedButton.icon(
                onPressed: _working ? null : _checkSentFolder,
                icon: const Icon(Icons.search, size: 16),
                label: Text(
                  _s.t('Проверить «Отправленные»', 'Check Sent folder'),
                ),
              ),
              FilledButton.tonal(
                onPressed: _working ? null : () => _reconcile('sent'),
                child: Text(_s.t('Письмо ушло (Отправлено)', 'Already sent')),
              ),
              OutlinedButton(
                onPressed: _working ? null : () => _reconcile('draft_ready'),
                child: Text(
                  _s.t(
                    'Не ушло (Вернуть черновик)',
                    'Not sent (Return to draft)',
                  ),
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }

  Widget _calendarUnknownBanner() {
    return SectionCard(
      icon: Icons.event_busy_outlined,
      title: _s.t(
        'Исход записи в календарь неизвестен',
        'Calendar operation outcome uncertain',
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            _s.t(
              'Ответ от Calendar MCP был потерян во время создания встречи. Повторное создание заблокировано, чтобы избежать дубликата. Проверьте состояние в Calendar MCP или сбросьте статус:',
              'Response from Calendar MCP was lost while creating the event. Duplicate creation is blocked. Verify against Calendar MCP or reset status:',
            ),
          ),
          if (_calReconcileNote != null) ...[
            const SizedBox(height: 8),
            Text(
              _calReconcileNote!,
              style: Theme.of(context).textTheme.bodySmall
                  ?.copyWith(fontWeight: FontWeight.w600),
            ),
          ],
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              FilledButton.tonalIcon(
                onPressed: _working
                    ? null
                    : () => _reconcileCalendar('verify', apply: true),
                icon: const Icon(Icons.fact_check_outlined, size: 16),
                label: Text(
                  _s.t('Проверить в календаре', 'Verify in Calendar'),
                ),
              ),
              OutlinedButton(
                onPressed: _working
                    ? null
                    : () => _reconcileCalendar('confirm_absent'),
                child: Text(
                  _s.t('События нет (Сбросить)', 'Not created (Reset)'),
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }

  static String _formatBytes(int bytes) {
    if (bytes < 1024) return '$bytes B';
    if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
    return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
  }

  Future<void> _download(EmailAttachment att) async {
    if (_working) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text(_s.t('Скачать вложение?', 'Download attachment?')),
        content: Text(
          '${att.filename}\n${_s.t("Содержимое не проверено антивирусом. Открывайте только знакомые файлы.", "Content has not been scanned. Open only files you recognize.")}',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: Text(_s.cancel),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: Text(_s.t('Скачать', 'Download')),
          ),
        ],
      ),
    );
    if (!mounted || confirmed != true) return;
    setState(() => _working = true);
    try {
      final bytes = await widget.api.downloadAttachment(widget.uid, att);
      if (!mounted) return;
      final location = await saveAttachment(att.filename, bytes);
      if (mounted) {
        _toast(location ?? _s.t('Скачивание начато', 'Download started'));
      }
    } catch (_) {
      if (mounted) {
        _toast(
          _s.t('Не удалось сохранить вложение', 'Could not save attachment'),
        );
      }
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Widget _attachmentsCard(List<EmailAttachment> items) {
    final s = Theme.of(context).colorScheme;
    return SectionCard(
      icon: Icons.attach_file,
      title: '${_s.t("Вложения", "Attachments")} (${items.length})',
      child: Column(
        children: [
          for (final att in items)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Row(
                children: [
                  Icon(
                    att.blockedReason.isNotEmpty
                        ? Icons.block
                        : Icons.insert_drive_file_outlined,
                    size: 18,
                    color: att.blockedReason.isNotEmpty
                        ? s.error
                        : s.onSurfaceVariant,
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          att.filename,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(fontWeight: FontWeight.w600),
                        ),
                        Text(
                          '${att.contentType} · ${_formatBytes(att.sizeBytes)}',
                          style: Theme.of(context).textTheme.bodySmall
                              ?.copyWith(color: s.onSurfaceVariant),
                        ),
                      ],
                    ),
                  ),
                  if (att.blockedReason.isNotEmpty)
                    Pill(
                      label: _s.t('Заблокировано', 'Blocked'),
                      bg: statusColors(context, 'error').$1,
                      fg: statusColors(context, 'error').$2,
                    )
                  else if (att.downloadable)
                    IconButton(
                      tooltip: _s.t('Скачать вложение', 'Download attachment'),
                      icon: const Icon(Icons.download_outlined),
                      onPressed: _working ? null : () => _download(att),
                    ),
                ],
              ),
            ),
        ],
      ),
    );
  }

  Widget _authResultsCard(MailAuthResults auth) {
    final s = Theme.of(context).colorScheme;
    final parts = [
      if (auth.spf.isNotEmpty) 'SPF: ${auth.spf}',
      if (auth.dkim.isNotEmpty) 'DKIM: ${auth.dkim}',
      if (auth.dmarc.isNotEmpty) 'DMARC: ${auth.dmarc}',
    ];
    return SectionCard(
      icon: Icons.info_outline,
      title: _s.t(
        'Проверка отправителя (заголовки)',
        'Sender authentication headers',
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            _s.t(
              'Заголовок ${auth.authServId} не подтверждён. Имя сервера можно подделать.',
              'Header ${auth.authServId} is unverified. The server name can be forged.',
            ),
            style: Theme.of(context).textTheme.bodySmall
                ?.copyWith(color: s.onSurfaceVariant),
          ),
          if (parts.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(
              parts.join(' · '),
              style: const TextStyle(fontWeight: FontWeight.w600),
            ),
          ],
          if (auth.warning.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(auth.warning, style: TextStyle(color: s.error)),
          ],
        ],
      ),
    );
  }

  Widget _suspiciousBanner(Email e) {
    final (bg, fg) = statusColors(context, 'error');
    return Container(
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(12),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(Icons.gpp_maybe, color: fg),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  e.status == 'spam'
                      ? _s.t('Приглушено как спам', 'Muted as spam')
                      : _s.t(
                          'Похоже на мошенничество',
                          'Potential phishing / fraud',
                        ),
                  style: TextStyle(color: fg, fontWeight: FontWeight.w700),
                ),
                const SizedBox(height: 4),
                Text(
                  [
                    if (e.suspicionReason.isNotEmpty) e.suspicionReason,
                    _s.t(
                      'Не переходи по ссылкам и ничего не отправляй, пока не проверишь.',
                      'Do not follow links or send money/data until verified.',
                    ),
                  ].join('\n'),
                  style: TextStyle(color: fg),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _calendar(Email e) {
    final theme = Theme.of(context);
    final s = theme.colorScheme;
    final start = parseLocal(e.meetingStart);
    final end = parseLocal(e.meetingEnd);
    final inCalendar = e.calendarEventId.isNotEmpty;

    return SectionCard(
      icon: Icons.event_outlined,
      title: _s.t('Календарь и встреча', 'Calendar & Meeting'),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (start != null)
            Container(
              padding: const EdgeInsets.all(12),
              decoration: BoxDecoration(
                color: s.primaryContainer.withValues(alpha: 0.45),
                borderRadius: BorderRadius.circular(10),
              ),
              child: Row(
                children: [
                  Icon(Icons.schedule, color: s.primary, size: 20),
                  const SizedBox(width: 10),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          e.meetingTitle.isEmpty
                              ? _s.t('Встреча', 'Meeting')
                              : e.meetingTitle,
                          style: const TextStyle(fontWeight: FontWeight.w600),
                        ),
                        Text(
                          '${dayTitle(start, isEn: _s.isEn)}, ${hhmm(start)}'
                          '${end != null ? '–${hhmm(end)}' : ''}',
                          style: theme.textTheme.bodySmall,
                        ),
                      ],
                    ),
                  ),
                  if (inCalendar)
                    Pill(
                      label: _s.t('В календаре', 'In calendar'),
                      bg: statusColors(context, 'ok').$1,
                      fg: statusColors(context, 'ok').$2,
                    ),
                ],
              ),
            ),
          if (e.calendarNote.isNotEmpty) ...[
            if (start != null) const SizedBox(height: 8),
            Text(
              e.calendarNote,
              style: theme.textTheme.bodySmall?.copyWith(
                color: s.onSurfaceVariant,
              ),
            ),
          ],
          if (e.canAddToCalendar) ...[
            const SizedBox(height: 10),
            FilledButton.tonalIcon(
              onPressed: _working ? null : _addToCalendar,
              icon: const Icon(Icons.event_available, size: 18),
              label: Text(_s.t('В календарь', 'Add to calendar')),
            ),
          ],
        ],
      ),
    );
  }

  Widget _draftEditor(Email e) {
    final editable = const {
      'pending',
      'draft_ready',
      'draft_failed',
    }.contains(e.status);
    final s = Theme.of(context).colorScheme;
    return SectionCard(
      icon: Icons.edit_note,
      title: _s.t('Черновик ответа', 'Reply Draft'),
      trailing: Wrap(
        spacing: 6,
        runSpacing: 4,
        crossAxisAlignment: WrapCrossAlignment.center,
        children: [
          if (_draftEdited || _restoredLocalDraft)
            Pill(
              label: _s.t('Не сохранено', 'Unsaved'),
              bg: statusColors(context, 'pending').$1,
              fg: statusColors(context, 'pending').$2,
            ),
          if (editable && _draftEdited && _draft.text.trim().isNotEmpty)
            TextButton(
              onPressed: _working ? null : _saveDraftOnly,
              child: Text(_s.save),
            ),
        ],
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          TextField(
            controller: _draft,
            readOnly: !editable || _working,
            minLines: 4,
            maxLines: 12,
            decoration: InputDecoration(
              hintText: _s.t(
                'Введите или отредактируйте текст ответа…',
                'Write or edit your reply…',
              ),
            ),
          ),
          if (_restoredLocalDraft) ...[
            const SizedBox(height: 6),
            Text(
              _s.t(
                'Восстановлена локальная правка. Нажмите «Сохранить» или «Отправить».',
                'Local unsaved edits restored. Click Save or Send.',
              ),
              style: TextStyle(fontSize: 12, color: s.onSurfaceVariant),
            ),
          ],
        ],
      ),
    );
  }

  Widget _actions(Email e) {
    final s = Theme.of(context).colorScheme;
    Widget bar(List<Widget> buttons) => Container(
      padding: const EdgeInsets.fromLTRB(16, 10, 16, 14),
      decoration: BoxDecoration(
        color: s.surfaceContainer,
        border: Border(top: BorderSide(color: s.outlineVariant)),
      ),
      child: SafeArea(
        top: false,
        child: Wrap(spacing: 8, runSpacing: 8, children: buttons),
      ),
    );

    if (e.busy) {
      return bar([
        Row(
          children: [
            const SizedBox(
              width: 18,
              height: 18,
              child: CircularProgressIndicator(strokeWidth: 2),
            ),
            const SizedBox(width: 12),
            Text(statusLabel(e.status, isEn: _s.isEn)),
          ],
        ),
      ]);
    }

    switch (e.status) {
      case 'pending':
        if (e.suspicious) {
          return bar([
            FilledButton.icon(
              onPressed: _working ? null : () => _act('reject'),
              icon: const Icon(Icons.block, size: 18),
              label: Text(_s.t('Отклонить', 'Reject')),
            ),
            OutlinedButton(
              onPressed: _working
                  ? null
                  : () => setState(() => _showManualDraft = true),
              child: Text(_s.t('Написать вручную', 'Write manually')),
            ),
          ]);
        }
        return bar([
          FilledButton.icon(
            onPressed: _working ? null : () => _act('confirm'),
            icon: const Icon(Icons.auto_awesome, size: 18),
            label: Text(_s.t('Подтвердить', 'Generate draft')),
          ),
          OutlinedButton(
            onPressed: _working
                ? null
                : () => setState(() => _showManualDraft = true),
            child: Text(_s.t('Написать вручную', 'Write manually')),
          ),
          TextButton(
            onPressed: _working ? null : () => _act('reject'),
            child: Text(_s.t('Отклонить', 'Reject')),
          ),
        ]);
      case 'draft_ready':
        return bar([
          FilledButton.icon(
            onPressed: _working ? null : _send,
            icon: const Icon(Icons.send, size: 18),
            label: Text(_s.t('Отправить', 'Send')),
          ),
          OutlinedButton.icon(
            onPressed: _working ? null : _redraft,
            icon: const Icon(Icons.refresh, size: 18),
            label: Text(_s.t('Переписать', 'Redraft')),
          ),
          TextButton(
            onPressed: _working ? null : () => _act('skip'),
            child: Text(_s.t('Без ответа', 'Skip')),
          ),
        ]);
      case 'draft_failed':
        return bar([
          FilledButton.icon(
            onPressed: _working ? null : _redraft,
            icon: const Icon(Icons.refresh, size: 18),
            label: Text(_s.t('Повторить черновик', 'Retry draft')),
          ),
          OutlinedButton(
            onPressed: _working
                ? null
                : () => setState(() => _showManualDraft = true),
            child: Text(_s.t('Написать вручную', 'Write manually')),
          ),
          TextButton(
            onPressed: _working ? null : () => _act('skip'),
            child: Text(_s.t('Без ответа', 'Skip')),
          ),
        ]);
      case 'spam':
        return bar([
          FilledButton.tonal(
            onPressed: _working ? null : () => _act('not_spam'),
            child: Text(_s.t('Не спам', 'Not spam')),
          ),
        ]);
      default:
        return const SizedBox.shrink();
    }
  }
}
