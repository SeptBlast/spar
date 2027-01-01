import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import type { AIPreview } from '@/transport/types'

/** PreviewDialog shows the exact request before it is sent; Cancel sends nothing. */
export function PreviewDialog({ preview, onSend, onCancel }: { preview: AIPreview; onSend(): void; onCancel(): void }) {
  return (
    <Dialog open onOpenChange={(open) => !open && onCancel()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>What will be sent</DialogTitle>
          <DialogDescription>
            To {preview.provider} ({preview.local ? 'local' : 'not local'}), about {preview.tokens} tokens.
          </DialogDescription>
        </DialogHeader>
        <pre
          tabIndex={0}
          aria-label="Request body"
          className="max-h-[50vh] overflow-auto rounded border bg-muted/30 p-2 text-xs whitespace-pre-wrap"
        >
          {preview.body}
        </pre>
        <DialogFooter>
          <Button variant="outline" onClick={onCancel}>
            Cancel
          </Button>
          <Button onClick={onSend}>Send</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
