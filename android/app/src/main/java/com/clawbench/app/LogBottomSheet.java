package com.clawbench.app;

import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.LayoutInflater;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import android.widget.Toast;

import androidx.annotation.NonNull;
import androidx.annotation.Nullable;
import androidx.recyclerview.widget.LinearLayoutManager;
import androidx.recyclerview.widget.RecyclerView;

import com.google.android.material.bottomsheet.BottomSheetDialogFragment;

import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Date;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;

public class LogBottomSheet extends BottomSheetDialogFragment {

    private static final SimpleDateFormat TIME_FORMAT = new SimpleDateFormat("HH:mm:ss", Locale.ROOT);
    private static final SimpleDateFormat TIME_FORMAT_MILLIS = new SimpleDateFormat("HH:mm:ss.SSS", Locale.ROOT);

    private RecyclerView recyclerView;
    private TextView emptyView;
    private LogAdapter adapter;
    private final Handler uiHandler = new Handler(Looper.getMainLooper());

    private char currentFilter = '\0'; // '\0' = all

    // Selected log entry sequence numbers (unique identity, unlike timestamps which can collide)
    private final Set<Long> selectedSeqs = new HashSet<>();

    /** 日志面板的配色：跟着 Web 的主题走（见 BrowserActivity.applyThemeColors）。 */
    private ThemePalette palette = null;

    /** 视图根节点，主题变化时重刷用（onDestroyView 里清掉）。 */
    private View rootView = null;

    /** 选中行的底色：主题强调色混 12% 不透明（与网页里的选中态同一套）。 */
    private int selectionColor() {
        return FloatingThemeColors.accentTint(palette != null ? palette.accent : 0xFF58a6ff);
    }
    private Runnable refreshRunnable;
    private static final long REFRESH_INTERVAL_MS = 500;

    public static LogBottomSheet newInstance() {
        return new LogBottomSheet();
    }

    @Nullable
    @Override
    public View onCreateView(@NonNull LayoutInflater inflater, @Nullable ViewGroup container, @Nullable Bundle savedInstanceState) {
        return inflater.inflate(R.layout.bottom_sheet_log, container, false);
    }

    @Override
    public void onViewCreated(@NonNull View view, @Nullable Bundle savedInstanceState) {
        super.onViewCreated(view, savedInstanceState);

        rootView = view;
        recyclerView = view.findViewById(R.id.logRecyclerView);
        emptyView = view.findViewById(R.id.logEmptyView);
        // 优先用浏览器页面当前用的主题（它可能来自 Intent / 广播，比本进程读
        // 偏好更准），拿不到才回落到偏好。
        String hostTheme = getThemeIdFromHost();
        palette = (hostTheme != null && !hostTheme.isEmpty())
                ? ThemePalette.forId(hostTheme)
                : ThemePalette.current(requireContext());
        applyThemeColors(view);

        adapter = new LogAdapter();
        LinearLayoutManager layoutManager = new LinearLayoutManager(requireContext());
        recyclerView.setLayoutManager(layoutManager);
        recyclerView.setAdapter(adapter);

        // Filter chips with visual selection
        TextView filterAll = view.findViewById(R.id.filterAll);
        TextView filterError = view.findViewById(R.id.filterError);
        TextView filterWarn = view.findViewById(R.id.filterWarn);
        TextView filterLog = view.findViewById(R.id.filterLog);

        View.OnClickListener filterClick = v -> {
            if (v.getId() == R.id.filterAll) currentFilter = '\0';
            else if (v.getId() == R.id.filterError) currentFilter = 'E';
            else if (v.getId() == R.id.filterWarn) currentFilter = 'W';
            else if (v.getId() == R.id.filterLog) currentFilter = 'D';
            selectedSeqs.clear(); // Clear selections when filter changes to avoid stale phantom selections
            updateFilterChips(filterAll, filterError, filterWarn, filterLog);
            refreshList();
        };
        filterAll.setOnClickListener(filterClick);
        filterError.setOnClickListener(filterClick);
        filterWarn.setOnClickListener(filterClick);
        filterLog.setOnClickListener(filterClick);
        // Set initial selection
        updateFilterChips(filterAll, filterError, filterWarn, filterLog);

        // Clear
        view.findViewById(R.id.btnClearLog).setOnClickListener(v -> {
            getLogBuffer().clear();
            selectedSeqs.clear();
            refreshList();
        });

        // Select all / deselect all toggle
        TextView btnSelectAll = view.findViewById(R.id.btnSelectAll);
        btnSelectAll.setOnClickListener(v -> {
            List<BrowserLogBuffer.Entry> filtered = getFilteredEntries();
            if (isAllSelected(filtered)) {
                // Deselect all
                selectedSeqs.clear();
            } else {
                // Select all visible entries
                for (BrowserLogBuffer.Entry e : filtered) {
                    selectedSeqs.add(e.seq);
                }
            }
            refreshList(true); // force refresh to update selection styles
        });

        // Copy: 选中的日志（没选就全部）放进剪贴板
        view.findViewById(R.id.btnCopyLog).setOnClickListener(v -> copyLogs());

        refreshList();

        // Auto-refresh every 500ms
        refreshRunnable = () -> {
            refreshList();
            uiHandler.postDelayed(refreshRunnable, REFRESH_INTERVAL_MS);
        };
        uiHandler.postDelayed(refreshRunnable, REFRESH_INTERVAL_MS);
    }

    @Override
    public void onStart() {
        super.onStart();
        // Expand bottom sheet to full screen, but use MATCH_PARENT so ADJUST_RESIZE can shrink it
        // when the keyboard appears
        if (getDialog() != null) {
            com.google.android.material.bottomsheet.BottomSheetDialog dialog =
                    (com.google.android.material.bottomsheet.BottomSheetDialog) getDialog();
            android.view.View bottomSheet = dialog.findViewById(com.google.android.material.R.id.design_bottom_sheet);
            if (bottomSheet != null) {
                com.google.android.material.bottomsheet.BottomSheetBehavior<?> behavior =
                        com.google.android.material.bottomsheet.BottomSheetBehavior.from(bottomSheet);
                behavior.setSkipCollapsed(true);
                behavior.setExpandedOffset(0);
                bottomSheet.getLayoutParams().height = ViewGroup.LayoutParams.MATCH_PARENT;
                behavior.setState(com.google.android.material.bottomsheet.BottomSheetBehavior.STATE_EXPANDED);
            }
        }
    }

    @Override
    public void onDestroyView() {
        super.onDestroyView();
        rootView = null;
        if (refreshRunnable != null) {
            uiHandler.removeCallbacks(refreshRunnable);
        }
    }

    /**
     * 把主题配色刷到日志面板自己的控件上。
     *
     * 布局里的 @color/browser_* 是 gruvbox-dark 的死值，不刷的话浅色主题下
     * 这块会是一整片深色。
     */
    private void applyThemeColors(View root) {
        if (palette == null || root == null) return;
        root.setBackgroundColor(palette.bgSecondary);

        int[] titles = {R.id.filterAll, R.id.filterLog};
        for (int id : titles) {
            View v = root.findViewById(id);
            if (v instanceof TextView) ((TextView) v).setTextColor(palette.textSecondary);
        }
        View filterError = root.findViewById(R.id.filterError);
        if (filterError instanceof TextView) ((TextView) filterError).setTextColor(palette.error);
        View filterWarn = root.findViewById(R.id.filterWarn);
        if (filterWarn instanceof TextView) ((TextView) filterWarn).setTextColor(palette.warning);

        View empty = root.findViewById(R.id.logEmptyView);
        if (empty instanceof TextView) ((TextView) empty).setTextColor(palette.textHint);

        View selectAll = root.findViewById(R.id.btnSelectAll);
        if (selectAll instanceof TextView) ((TextView) selectAll).setTextColor(palette.accent);
        View clear = root.findViewById(R.id.btnClearLog);
        if (clear instanceof TextView) ((TextView) clear).setTextColor(palette.textSecondary);
        View copy = root.findViewById(R.id.btnCopyLog);
        if (copy instanceof TextView) ((TextView) copy).setTextColor(palette.accent);

        View title = root.findViewById(R.id.logTitle);
        if (title instanceof TextView) ((TextView) title).setTextColor(palette.textPrimary);

        View icon = root.findViewById(R.id.logTitleIcon);
        if (icon instanceof android.widget.ImageView) {
            ((android.widget.ImageView) icon).setImageTintList(
                    android.content.res.ColorStateList.valueOf(palette.textSecondary));
        }
        // 分隔线：与 --border-color 同值（主题里就是 bg-tertiary）
        for (int id : new int[]{R.id.logHandle, R.id.logBottomDivider}) {
            View v = root.findViewById(id);
            if (v != null) v.setBackgroundColor(palette.bgTertiary);
        }
    }

    private void updateFilterChips(TextView all, TextView error, TextView warn, TextView log) {
        all.setActivated(currentFilter == '\0');
        error.setActivated(currentFilter == 'E');
        warn.setActivated(currentFilter == 'W');
        log.setActivated(currentFilter == 'D');
        // Dim unselected tabs
        all.setAlpha(currentFilter == '\0' ? 1.0f : 0.5f);
        error.setAlpha(currentFilter == 'E' ? 1.0f : 0.5f);
        warn.setAlpha(currentFilter == 'W' ? 1.0f : 0.5f);
        log.setAlpha(currentFilter == 'D' ? 1.0f : 0.5f);
    }

    private BrowserLogBuffer getLogBuffer() {
        if (getActivity() instanceof BrowserActivity) {
            return ((BrowserActivity) getActivity()).getLogBuffer();
        }
        // Should not happen — LogBottomSheet is only used within BrowserActivity
        throw new IllegalStateException("LogBottomSheet requires BrowserActivity host");
    }

    private List<BrowserLogBuffer.Entry> getFilteredEntries() {
        List<BrowserLogBuffer.Entry> all = getLogBuffer().getEntries();
        List<BrowserLogBuffer.Entry> filtered = new ArrayList<>();
        for (BrowserLogBuffer.Entry e : all) {
            if (currentFilter != '\0' && e.level != currentFilter) continue;
            filtered.add(e);
        }
        return filtered;
    }

    private boolean isAllSelected(List<BrowserLogBuffer.Entry> filtered) {
        if (filtered.isEmpty()) return false;
        for (BrowserLogBuffer.Entry e : filtered) {
            if (!selectedSeqs.contains(e.seq)) return false;
        }
        return true;
    }

    private List<BrowserLogBuffer.Entry> getSelectedEntries() {
        List<BrowserLogBuffer.Entry> filtered = getFilteredEntries();
        List<BrowserLogBuffer.Entry> selected = new ArrayList<>();
        for (BrowserLogBuffer.Entry e : filtered) {
            if (selectedSeqs.contains(e.seq)) selected.add(e);
        }
        return selected;
    }

    /**
     * 把日志行拼成纯文本（一行一条），给「复制」用。
     *
     * 以前这里还会包一层 ```log 代码块、并截到 10000 字——那是给「发送到会话」
     * 用的（Markdown 里得是代码块）。现在只复制到剪贴板，纯文本更合适。
     */
    private String formatEntries(List<BrowserLogBuffer.Entry> entries) {
        StringBuilder sb = new StringBuilder();
        for (BrowserLogBuffer.Entry e : entries) {
            sb.append(String.format(Locale.ROOT, "%s %c/%s: %s\n",
                    TIME_FORMAT_MILLIS.format(new Date(e.ts)), e.level, e.tag, e.msg));
        }
        return sb.toString().trim();
    }

    /** 从宿主页面取它当前用的主题 id；取不到返回 null。 */
    private String getThemeIdFromHost() {
        android.app.Activity host = getActivity();
        if (host instanceof BrowserActivity) {
            return ((BrowserActivity) host).getCurrentThemeId();
        }
        return null;
    }

    /**
     * 面板开着时主题变了：按传进来的主题 id 刷一遍颜色。
     *
     * 由 {@link BrowserActivity} 收到主题变化广播后调用。主题 id 是那边传过来
     * 的，不在这里读偏好——本页面跑在 :browser 独立进程，偏好文件里刚写进去的
     * 新值不一定看得到。
     *
     * @param themeId 新的主题 id；null 或空表示没拿到，保持原样不动
     */
    void refreshTheme(String themeId) {
        if (!isAdded()) return;
        if (themeId == null || themeId.isEmpty()) return;
        palette = ThemePalette.forId(themeId);
        if (rootView != null) applyThemeColors(rootView);
        if (adapter != null) adapter.notifyDataSetChanged();
    }

    /** 复制日志：选中了几条就复制那几条，一条都没选就复制当前筛选下的全部。 */
    private void copyLogs() {
        List<BrowserLogBuffer.Entry> selected = getSelectedEntries();
        List<BrowserLogBuffer.Entry> toCopy = selected.isEmpty() ? getFilteredEntries() : selected;
        if (toCopy.isEmpty()) {
            Toast.makeText(requireContext(), R.string.browser_log_empty, Toast.LENGTH_SHORT).show();
            return;
        }
        ClipboardManager clipboard = (ClipboardManager) requireContext().getSystemService(Context.CLIPBOARD_SERVICE);
        clipboard.setPrimaryClip(ClipData.newPlainText("log", formatEntries(toCopy)));
        Toast.makeText(requireContext(), R.string.browser_log_copied, Toast.LENGTH_SHORT).show();
    }

    private void refreshList() {
        refreshList(false);
    }

    private void refreshList(boolean forceRefresh) {
        List<BrowserLogBuffer.Entry> filtered = getFilteredEntries();
        int oldCount = adapter.getItemCount();
        adapter.setEntries(filtered, forceRefresh);
        recyclerView.setVisibility(filtered.isEmpty() ? View.GONE : View.VISIBLE);
        emptyView.setVisibility(filtered.isEmpty() ? View.VISIBLE : View.GONE);

        // Update select all button text based on current selection state
        if (getView() != null) {
            TextView btnSelectAll = getView().findViewById(R.id.btnSelectAll);
            if (btnSelectAll != null) {
                btnSelectAll.setText(isAllSelected(filtered)
                        ? R.string.browser_log_deselect_all
                        : R.string.browser_log_select_all);
            }
        }

        // Auto-scroll to bottom when new entries arrive and user is already at the bottom
        if (filtered.size() > oldCount && recyclerView.getLayoutManager() instanceof LinearLayoutManager) {
            LinearLayoutManager lm = (LinearLayoutManager) recyclerView.getLayoutManager();
            int lastVisible = lm.findLastCompletelyVisibleItemPosition();
            if (lastVisible >= oldCount - 1 || oldCount == 0) {
                recyclerView.scrollToPosition(filtered.size() - 1);
            }
        }
    }

    // --- RecyclerView Adapter ---

    private class LogAdapter extends RecyclerView.Adapter<LogAdapter.ViewHolder> {

        private List<BrowserLogBuffer.Entry> entries = Collections.emptyList();

        void setEntries(List<BrowserLogBuffer.Entry> entries, boolean forceRefresh) {
            int oldSize = this.entries.size();
            int newSize = entries.size();
            // Skip update if nothing changed (avoids unnecessary rebinds on 500ms auto-refresh)
            // Check both first and last entry seq to catch circular buffer head eviction
            if (!forceRefresh && oldSize == newSize && !entries.isEmpty() && !this.entries.isEmpty()) {
                if (this.entries.get(0).seq == entries.get(0).seq
                        && this.entries.get(oldSize - 1).seq == entries.get(newSize - 1).seq) return;
            }
            this.entries = entries;
            if (forceRefresh || oldSize == 0 || newSize != oldSize) {
                notifyDataSetChanged();
            } else if (newSize > oldSize && newSize <= oldSize + 20) {
                notifyItemRangeInserted(oldSize, newSize - oldSize);
            } else {
                notifyDataSetChanged();
            }
        }

        @NonNull
        @Override
        public ViewHolder onCreateViewHolder(@NonNull ViewGroup parent, int viewType) {
            TextView tv = new TextView(parent.getContext());
            tv.setPadding(8, 3, 8, 3);
            tv.setTextSize(12);
            tv.setTypeface(android.graphics.Typeface.MONOSPACE);
            if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.M) {
                tv.setBreakStrategy(android.text.Layout.BREAK_STRATEGY_SIMPLE);
            }
            RecyclerView.LayoutParams lp = new RecyclerView.LayoutParams(
                    RecyclerView.LayoutParams.MATCH_PARENT, RecyclerView.LayoutParams.WRAP_CONTENT);
            tv.setLayoutParams(lp);
            return new ViewHolder(tv);
        }

        @Override
        public void onBindViewHolder(@NonNull ViewHolder holder, int position) {
            BrowserLogBuffer.Entry entry = entries.get(position);
            String time = TIME_FORMAT.format(new Date(entry.ts));
            String levelLabel;
            switch (entry.level) {
                case 'E': levelLabel = "ERR"; break;
                case 'W': levelLabel = "WRN"; break;
                default:  levelLabel = "LOG"; break;
            }
            String text = time + " " + levelLabel + " " + entry.tag + ": " + entry.msg;

            TextView tv = (TextView) holder.itemView;
            tv.setText(text);

            boolean isSelected = selectedSeqs.contains(entry.seq);
            tv.setBackgroundColor(isSelected ? selectionColor() : 0x00000000);

            switch (entry.level) {
                case 'E': tv.setTextColor(palette.error); break;
                case 'W': tv.setTextColor(palette.warning); break;
                default:  tv.setTextColor(palette.textSecondary); break;
            }

            tv.setOnClickListener(v -> {
                if (selectedSeqs.contains(entry.seq)) {
                    selectedSeqs.remove(entry.seq);
                } else {
                    selectedSeqs.add(entry.seq);
                }
                int pos = holder.getAdapterPosition();
                if (pos != RecyclerView.NO_POSITION) {
                    notifyItemChanged(pos);
                }
            });

            tv.setOnLongClickListener(v -> {
                ClipboardManager clipboard = (ClipboardManager) requireContext().getSystemService(Context.CLIPBOARD_SERVICE);
                clipboard.setPrimaryClip(ClipData.newPlainText("log", text));
                Toast.makeText(requireContext(), R.string.browser_log_copied, Toast.LENGTH_SHORT).show();
                return true;
            });
        }

        @Override
        public int getItemCount() {
            return entries.size();
        }

        class ViewHolder extends RecyclerView.ViewHolder {
            ViewHolder(TextView itemView) {
                super(itemView);
            }
        }
    }
}
