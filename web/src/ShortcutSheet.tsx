export function ShortcutSheet({ open, onClose }: { open: boolean; onClose: () => void }) {
  if (!open) {
    return null;
  }
  return (
    <div className="modal" role="dialog" aria-modal="true" aria-label="Keyboard shortcuts">
      <header className="card-header">
        <h2>Keyboard shortcuts</h2>
        <button type="button" onClick={onClose}>
          Close
        </button>
      </header>
      <ul>
        <li>
          <kbd>j</kbd> / <kbd>k</kbd> move through the review queue
        </li>
        <li>
          <kbd>a</kbd> accept the selected proposal
        </li>
        <li>
          <kbd>r</kbd> reject the selected proposal
        </li>
        <li>
          <kbd>e</kbd> focus field correction
        </li>
        <li>
          <kbd>p</kbd> pin the accepted value
        </li>
        <li>
          <kbd>?</kbd> open this sheet
        </li>
      </ul>
    </div>
  );
}
