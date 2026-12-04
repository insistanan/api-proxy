const colors: Record<string, string> = {
  primary: 'text-primary',
  secondary: 'text-secondary',
  success: 'text-success',
  warning: 'text-warning',
  error: 'text-destructive',
  destructive: 'text-destructive',
  info: 'text-info',
  accent: 'text-accent'
}
export function colorClass(color?: string) {
  return color ? (colors[color] ?? '') : ''
}
export function toneClass(color = 'primary', solid = false) {
  const tones: Record<string, string[]> = {
    primary: [
      'bg-primary/14 text-primary border-primary/32 hover:bg-primary/20 hover:border-primary/45',
      'bg-primary text-primary-foreground border-primary'
    ],
    secondary: [
      'bg-muted/85 text-foreground border-border hover:bg-muted hover:border-input',
      'bg-secondary text-secondary-foreground border-secondary'
    ],
    success: [
      'bg-success/14 text-success border-success/32 hover:bg-success/20 hover:border-success/45',
      'bg-success text-success-foreground border-success'
    ],
    warning: [
      'bg-warning/15 text-warning border-warning/35 hover:bg-warning/22 hover:border-warning/50',
      'bg-warning text-warning-foreground border-warning'
    ],
    error: [
      'bg-destructive/13 text-destructive border-destructive/32 hover:bg-destructive/20 hover:border-destructive/48',
      'bg-destructive text-destructive-foreground border-destructive'
    ],
    info: [
      'bg-info/14 text-info border-info/32 hover:bg-info/20 hover:border-info/45',
      'bg-info text-info-foreground border-info'
    ]
  }
  return (tones[color] ?? tones.primary)[solid ? 1 : 0]
}
