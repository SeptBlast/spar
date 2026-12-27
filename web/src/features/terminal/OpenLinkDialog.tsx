import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'

/** Asks before a link from terminal output leaves the app, showing all of it. */
export function OpenLinkDialog({ url, onOpen, onClose }: { url: string; onOpen(): void; onClose(): void }) {
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>Open link from terminal?</DialogTitle>
          <DialogDescription>A process in the pod printed this link. It opens in your browser.</DialogDescription>
        </DialogHeader>
        <p className="max-h-40 overflow-auto rounded-md border bg-muted p-2 font-mono text-xs break-all">{url}</p>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            Cancel
          </Button>
          <Button
            onClick={() => {
              onOpen()
              onClose()
            }}
          >
            Open in browser
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
