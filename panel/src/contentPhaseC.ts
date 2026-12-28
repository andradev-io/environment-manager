export const contentPhaseC = {
  nav: {
    audit: 'Audit',
    templates: 'Templates',
  },
  audit: {
    title: 'AUDIT LOG',
    empty: 'No audit entries yet. Changes made from the panel appear here.',
    emptyPage: 'No older entries.',
    exportButton: 'Export',
    exportingButton: 'Exporting...',
    exportHint: 'Export downloads every entry, rotated files included, as JSON Lines (oldest first).',
    limitLabel: 'Per page',
    newestButton: 'Newest',
    newerButton: 'Newer',
    olderButton: 'Older',
    pageLabel: (page: number) => `Page ${page}`,
    pageLoading: 'Loading entries...',
    columnTime: 'Time',
    columnWho: 'Who',
    columnMachine: 'Machine',
    columnOp: 'Operation',
    columnProfile: 'Profile',
    columnVariable: 'Variable',
    // The Details column names what an entry acted on besides the machine,
    // profile and variable, one labelled line each.
    columnDetails: 'Details',
    detailTarget: 'Target',
    detailServer: 'Server',
    detailRole: 'Access',
    detailGrants: 'Grants',
    detailGroup: 'Group',
    detailTags: 'Tags',
    columnResult: 'Result',
    resultOk: 'ok',
    resultError: 'error',
    exportError: 'Export failed',
  },
  templates: {
    title: 'TEMPLATES',
    empty: 'No templates stored on the parent. Create one to push profile variables to groups of machines.',
    createButton: 'New template',
    varNamesLabel: 'Variables',
    deleteButton: 'Delete',
    editButton: 'Edit',
    pushButton: 'Push to tags',
    // Accessible names of a template card's Edit, Push to tags and Delete
    // buttons: the visible text plus the template, so each card's buttons
    // are told apart.
    editLabel: (name: string) => `Edit template ${name}`,
    pushLabel: (name: string) => `Push to tags from template ${name}`,
    deleteLabel: (name: string) => `Delete template ${name}`,
    deleteConfirm: (name: string) => `Delete template ${name}? The stored values are removed with it.`,
    dialogTitleNew: 'New template',
    dialogTitleEdit: (name: string) => `Edit ${name} (values are never shown again)`,
    nameLabel: 'Name',
    variableLabel: 'Variable',
    valueLabel: 'Value',
    addVariableButton: 'Add variable',
    removeVariableButton: 'Remove',
    // Accessible names of a variable row's Value field and Remove button:
    // the visible text plus the row's variable (or its position while the
    // name is still empty), so each row's controls are told apart.
    valueLabelFor: (row: string) => `Value for ${row}`,
    // The row's Variable field holds the row's name itself, so it goes by
    // the row's position (unnamedRow): a name that changed with every
    // keystroke would tell nothing.
    variableLabelFor: (row: string) => `Variable for ${row}`,
    removeVariableLabel: (row: string) => `Remove ${row}`,
    unnamedRow: (position: number) => `row ${position}`,
    // A row repeating an earlier row's variable (which Save refuses) adds its
    // position, so the two rows' controls are still told apart.
    repeatedRow: (variable: string, position: string) => `${variable} (${position})`,
    saveButton: 'Save',
    savedNote: 'Saved. Values are stored on the parent and never shown again.',
    // Accessible names of the close buttons of the saved note and the delete
    // error, which can show together: "Close" plus what each one closes.
    savedNoteCloseLabel: 'Close saved note',
    deleteErrorCloseLabel: 'Close delete error',
    editEmptyNote: 'Values are never shown again. Leave a value empty to keep the stored one; use Remove to delete a variable.',
    keepPlaceholder: 'unchanged',
    duplicateVariable: (name: string) => `Variable ${name} appears twice.`,
    pushDialogTitle: (name: string) => `Push ${name} to machines with tags`,
    pushTagsLabel: 'Tags (comma separated)',
    pushButtonLabel: 'Push',
    pushResultsTitle: 'Results',
    pushResultOk: (machine: string) => `${machine}: ok`,
    pushResultError: (machine: string, error: string) => `${machine}: error — ${error}`,
    pushResultSkipped: (machine: string, reason: string) => `${machine}: skipped (${reason})`,
    pushNoMachines: 'No machine has these tags, so nothing was pushed.',
    pushError: 'Push failed',
  },
  tags: {
    editorTitle: (machine: string) => `Tags for ${machine}`,
    tagsLabel: 'Tags',
    // Accessible name of a machine card's Tags button: the visible text plus
    // the machine, so each card's button is told apart.
    tagsLabelFor: (machine: string) => `Tags for ${machine}`,
    newTagLabel: 'New tag',
    addButton: 'Add',
    removeButton: 'Remove',
    saveButton: 'Save',
    cancelButton: 'Cancel',
    maxTags: 'At most 8 tags per machine',
    savedNote: 'Tags saved.',
  },
} as const
