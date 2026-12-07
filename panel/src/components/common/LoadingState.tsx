import { Box, CircularProgress, Typography } from '@mui/material'
import { content } from '../../content'

export function LoadingState() {
  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', alignItems: 'center', py: 8 }}>
      <CircularProgress color="primary" />
      <Typography variant="body2" color="text.secondary" sx={{ mt: 2 }}>
        {content.common.loading}
      </Typography>
    </Box>
  )
}