import { Alert, Box, Button } from '@mui/material'
import { content } from '../../content'

interface ErrorStateProps {
  message: string
  onRetry?: () => void
}

export function ErrorState({ message, onRetry }: ErrorStateProps) {
  return (
    <Box sx={{ py: 4 }}>
      <Alert severity="error" sx={{ mb: 2 }}>
        {message || content.common.error}
      </Alert>
      {onRetry && (
        <Button variant="outlined" onClick={onRetry}>
          {content.common.retry}
        </Button>
      )}
    </Box>
  )
}