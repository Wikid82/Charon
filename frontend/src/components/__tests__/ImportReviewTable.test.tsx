import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, it, expect, vi, afterEach } from 'vitest'

import { mockImportPreview } from '../../test/mockData'
import ImportReviewTable from '../ImportReviewTable'

import type { ImportConflictDetail } from '../../api/import'

describe('ImportReviewTable', () => {
  const mockOnCommit = vi.fn(() => Promise.resolve())
  const mockOnCancel = vi.fn()

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('displays hosts to import', () => {
    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={[]}
        conflictDetails={{}}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    expect(screen.getByText('Review Imported Hosts')).toBeInTheDocument()
    expect(screen.getByText('test.example.com')).toBeInTheDocument()
  })

  it('displays conflicts with resolution dropdowns', () => {
    const conflicts = ['test.example.com']
    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={conflicts}
        conflictDetails={{}}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    expect(screen.getByText('test.example.com')).toBeInTheDocument()
    expect(screen.getByRole('combobox')).toBeInTheDocument()
  })

  it('displays errors', () => {
    const errors = ['Invalid Caddyfile syntax', 'Missing required field']

    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={[]}
        conflictDetails={{}}
        errors={errors}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    expect(screen.getByText('Issues found during parsing')).toBeInTheDocument()
    expect(screen.getByText('Invalid Caddyfile syntax')).toBeInTheDocument()
    expect(screen.getByText('Missing required field')).toBeInTheDocument()
  })

  it('calls onCommit with resolutions and names', async () => {
    const conflicts = ['test.example.com']
    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={conflicts}
        conflictDetails={{}}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    const dropdown = screen.getByRole('combobox') as HTMLSelectElement
    await userEvent.selectOptions(dropdown, 'overwrite')

    const commitButton = screen.getByText('Commit Import')
    await userEvent.click(commitButton)

    await waitFor(() => {
      expect(mockOnCommit).toHaveBeenCalledWith(
        { 'test.example.com': 'overwrite' },
        { 'test.example.com': 'test.example.com' }
      )
    })
  })

  it('calls onCancel when cancel button is clicked', async () => {
    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={[]}
        conflictDetails={{}}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    await userEvent.click(screen.getByText('Back'))
    expect(mockOnCancel).toHaveBeenCalledTimes(1)
  })

  it('shows conflict indicator on conflicting hosts', () => {
    const conflicts = ['test.example.com']
    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={conflicts}
        conflictDetails={{}}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    expect(screen.getByRole('combobox')).toBeInTheDocument()
    expect(screen.queryByText('No conflict')).not.toBeInTheDocument()
  })

  it('expands and collapses conflict details', async () => {
    const conflicts = ['test.example.com']
    const conflictDetails = {
      'test.example.com': {
        existing: {
          forward_scheme: 'http',
          forward_host: '192.168.1.1',
          forward_port: 8080,
          ssl_forced: true,
          websocket: true,
          enabled: true,
        },
        imported: {
          forward_scheme: 'http',
          forward_host: '192.168.1.2',
          forward_port: 9090,
          ssl_forced: false,
          websocket: false,
        },
      },
    }

    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={conflicts}
        conflictDetails={conflictDetails}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    // Initially collapsed
    expect(screen.queryByText('Current Configuration')).not.toBeInTheDocument()

    // Find and click expand button (it's the ▶ button)
    const expandButton = screen.getByText('▶')
    await userEvent.click(expandButton)

    // Now should show details
    expect(screen.getByText('Current Configuration')).toBeInTheDocument()
    expect(screen.getByText('Imported Configuration')).toBeInTheDocument()
    expect(screen.getByText('http://192.168.1.1:8080')).toBeInTheDocument()
    expect(screen.getByText('http://192.168.1.2:9090')).toBeInTheDocument()

    // Click collapse button
    const collapseButton = screen.getByText('▼')
    await userEvent.click(collapseButton)

    // Details should be hidden again
    expect(screen.queryByText('Current Configuration')).not.toBeInTheDocument()
  })

  it('shows recommendation based on configuration differences', async () => {
    const conflicts = ['test.example.com']
    const conflictDetails = {
      'test.example.com': {
        existing: {
          forward_scheme: 'http',
          forward_host: '192.168.1.1',
          forward_port: 8080,
          ssl_forced: true,
          websocket: false,
          enabled: true,
        },
        imported: {
          forward_scheme: 'http',
          forward_host: '192.168.1.1',
          forward_port: 8080,
          ssl_forced: false,
          websocket: false,
        },
      },
    }

    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={conflicts}
        conflictDetails={conflictDetails}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    // Expand to see recommendation
    const expandButton = screen.getByText('▶')
    await userEvent.click(expandButton)

    // Should show recommendation about config changes (SSL differs)
    expect(screen.getByText(/different SSL or WebSocket settings/i)).toBeInTheDocument()
  })

  it('highlights configuration differences', async () => {
    const conflicts = ['test.example.com']
    const conflictDetails = {
      'test.example.com': {
        existing: {
          forward_scheme: 'http',
          forward_host: '192.168.1.1',
          forward_port: 8080,
          ssl_forced: true,
          websocket: true,
          enabled: true,
        },
        imported: {
          forward_scheme: 'https',
          forward_host: '192.168.1.2',
          forward_port: 9090,
          ssl_forced: false,
          websocket: false,
        },
      },
    }

    render(
      <ImportReviewTable
        hosts={mockImportPreview.hosts}
        conflicts={conflicts}
        conflictDetails={conflictDetails}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

    const expandButton = screen.getByText('▶')
    await userEvent.click(expandButton)

    // Check for differences being displayed
    expect(screen.getByText('https://192.168.1.2:9090')).toBeInTheDocument()
    expect(screen.getByText('http://192.168.1.1:8080')).toBeInTheDocument()
  })
})

describe('ImportReviewTable protection changes and names', () => {
  const mockOnCommit = vi.fn(() => Promise.resolve())
  const mockOnCancel = vi.fn()

  const hosts = [
    { domain_names: 'a.example.com', name: 'Imported A' },
    { domain_names: 'b.example.com' },
  ]

  const buildDetail = (overrides: Partial<ImportConflictDetail> = {}): ImportConflictDetail => ({
    existing: {
      name: 'Stored A',
      forward_scheme: 'http',
      forward_host: '192.168.1.1',
      forward_port: 8080,
      ssl_forced: true,
      websocket: true,
      enabled: true,
      basic_auth_enabled: true,
      access_list_enabled: true,
      forward_auth_enabled: false,
    },
    imported: {
      forward_scheme: 'http',
      forward_host: '192.168.1.1',
      forward_port: 8080,
      ssl_forced: true,
      websocket: true,
      basic_auth_enabled: false,
    },
    protection_changes: [],
    ...overrides,
  })

  const renderReview = (
    conflictDetails: Record<string, ImportConflictDetail> | undefined,
    reviewHosts: Array<{ domain_names: string; name?: string }> = hosts,
    conflicts: string[] = ['a.example.com']
  ) =>
    render(
      <ImportReviewTable
        hosts={reviewHosts}
        conflicts={conflicts}
        conflictDetails={conflictDetails}
        errors={[]}
        onCommit={mockOnCommit}
        onCancel={mockOnCancel}
      />
    )

  afterEach(() => {
    vi.clearAllMocks()
  })

  it('pre-fills a conflicting row with the stored name and a non-conflicting row with its default', () => {
    renderReview({ 'a.example.com': buildDetail() })

    expect(screen.getByDisplayValue('Stored A')).toBeInTheDocument()
    expect(screen.queryByDisplayValue('Imported A')).not.toBeInTheDocument()
    expect(screen.getByDisplayValue('b.example.com')).toBeInTheDocument()
  })

  it('falls back to the imported name when the stored name is empty', () => {
    renderReview({ 'a.example.com': buildDetail({ existing: { ...buildDetail().existing, name: '' } }) })

    expect(screen.getByDisplayValue('Imported A')).toBeInTheDocument()
  })

  it('sends the stored name on commit when the name is left unchanged', async () => {
    renderReview({ 'a.example.com': buildDetail() })

    await userEvent.click(screen.getByRole('button', { name: 'Commit Import' }))

    await waitFor(() => expect(mockOnCommit).toHaveBeenCalledTimes(1))
    expect(mockOnCommit).toHaveBeenCalledWith(
      { 'a.example.com': 'keep' },
      { 'a.example.com': 'Stored A', 'b.example.com': 'b.example.com' }
    )
  })

  it('shows the password prompt and access list rows for an existing host', async () => {
    renderReview({ 'a.example.com': buildDetail() })

    await userEvent.click(screen.getByText('▶'))

    expect(screen.getAllByText('Password prompt:')).toHaveLength(2)
    expect(screen.getByText('Access list:')).toBeInTheDocument()
    expect(screen.getByText('Charon sign-in:')).toBeInTheDocument()
  })

  it('omits the protection rows when the response does not carry them', async () => {
    const legacyDetail: ImportConflictDetail = {
      existing: {
        forward_scheme: 'http',
        forward_host: '192.168.1.1',
        forward_port: 8080,
        ssl_forced: true,
        websocket: true,
        enabled: true,
      },
      imported: {
        forward_scheme: 'http',
        forward_host: '192.168.1.2',
        forward_port: 9090,
        ssl_forced: false,
        websocket: false,
      },
    }
    renderReview({ 'a.example.com': legacyDetail })

    await userEvent.click(screen.getByText('▶'))

    expect(screen.getByText('Current Configuration')).toBeInTheDocument()
    expect(screen.queryByText('Password prompt:')).not.toBeInTheDocument()
    expect(screen.queryByText('Access list:')).not.toBeInTheDocument()
    expect(screen.queryByText('Charon sign-in:')).not.toBeInTheDocument()
    expect(screen.getByText('Replace updates where traffic goes. The protection settings of this host stay as they are.'))
      .toBeInTheDocument()
  })

  it('states that the protection settings stay when there are no protection changes', async () => {
    renderReview({ 'a.example.com': buildDetail({ protection_changes: [] }) })

    await userEvent.click(screen.getByText('▶'))

    expect(
      screen.getByText('Replace updates where traffic goes. The protection settings of this host stay as they are.')
    ).toBeInTheDocument()
    expect(screen.queryByText('Replace updates where traffic goes and makes these changes:')).not.toBeInTheDocument()
  })

  it('lists one line per protection change code', async () => {
    renderReview({
      'a.example.com': buildDetail({
        protection_changes: [
          'basic_auth_added',
          'basic_auth_replaced',
          'basic_auth_not_applied_sign_in',
          'host_switched_off',
        ],
      }),
    })

    await userEvent.click(screen.getByText('▶'))

    expect(screen.getByText('Replace updates where traffic goes and makes these changes:')).toBeInTheDocument()
    expect(screen.getByText('The password prompt from the file is added to this host.')).toBeInTheDocument()
    expect(
      screen.getByText('The password prompt of this host is replaced with the one from the file.')
    ).toBeInTheDocument()
    expect(
      screen.getByText('This host uses Charon sign-in, so the password prompt from the file is not added.')
    ).toBeInTheDocument()
    expect(
      screen.getByText('This host is switched off because the password prompt from the file could not be imported.')
    ).toBeInTheDocument()
    expect(screen.queryByText('The protection settings of this host stay as they are.', { exact: false }))
      .not.toBeInTheDocument()
  })

  it('ignores an unknown protection change code but keeps the other lines', async () => {
    renderReview({
      'a.example.com': buildDetail({ protection_changes: ['some_future_code', 'basic_auth_added'] }),
    })

    await userEvent.click(screen.getByText('▶'))

    expect(screen.getByText('Replace updates where traffic goes and makes these changes:')).toBeInTheDocument()
    expect(screen.getByText('The password prompt from the file is added to this host.')).toBeInTheDocument()
    expect(screen.getAllByRole('listitem')).toHaveLength(1)
  })

  it('shows a notice naming the other imported sites that share the existing host', () => {
    renderReview({
      'a.example.com': buildDetail({ shared_with: ['c.example.com', 'd.example.com'] }),
    })

    expect(
      screen.getByText(
        'These imported sites match the same existing host: c.example.com, d.example.com. Each one set to replace it changes it in turn, and the last one wins.'
      )
    ).toBeInTheDocument()
  })

  it('does not describe the imported host status, which Replace leaves as stored', async () => {
    renderReview({ 'a.example.com': buildDetail() })

    await userEvent.click(screen.getByText('▶'))

    expect(screen.getByText('Imported Configuration')).toBeInTheDocument()
    expect(screen.queryByText('(Imported hosts are disabled by default)')).not.toBeInTheDocument()
    expect(screen.getAllByText('Status:')).toHaveLength(1)
  })

  it('does not show a shared-host notice when shared_with is absent or empty', () => {
    renderReview({
      'a.example.com': buildDetail({ shared_with: [] }),
    })

    expect(screen.queryByText(/These imported sites match the same existing host/)).not.toBeInTheDocument()
  })
})

describe('ImportReviewTable host warnings', () => {
  const baseHost = { forward_host: 'localhost', forward_port: 8080 }
  const warningText = 'Some requests to this site go to a different app; only the main app was imported.'
  const passwordWarning = 'A password prompt in this site could not be imported. Set a password on the host after import.'

  const conflictDetail: ImportConflictDetail = {
    existing: {
      forward_scheme: 'http',
      forward_host: 'localhost',
      forward_port: 8080,
      ssl_forced: false,
      websocket: false,
      enabled: true,
    },
    imported: {
      forward_scheme: 'http',
      forward_host: 'localhost',
      forward_port: 8080,
      ssl_forced: false,
      websocket: false,
    },
  }

  const renderTable = (hosts: Array<{ domain_names: string; warnings?: string[] | null }>, conflicts: string[] = []) =>
    render(
      <ImportReviewTable
        hosts={hosts}
        conflicts={conflicts}
        conflictDetails={{ 'conflict.example.com': conflictDetail }}
        errors={[]}
        onCommit={vi.fn(() => Promise.resolve())}
        onCancel={vi.fn()}
      />
    )

  it('renders a warning beneath a new host row with the exact backend text', () => {
    renderTable([{ ...baseHost, domain_names: 'new.example.com', warnings: [warningText] }])

    const list = screen.getByRole('list', { name: 'Import warnings for new.example.com' })
    expect(within(list).getByText(warningText)).toBeInTheDocument()
    expect(within(list).getAllByRole('listitem')).toHaveLength(1)
  })

  it('renders warnings for a conflicting host without expanding the details', () => {
    renderTable(
      [{ ...baseHost, domain_names: 'conflict.example.com', warnings: [passwordWarning] }],
      ['conflict.example.com']
    )

    const list = screen.getByRole('list', { name: 'Import warnings for conflict.example.com' })
    expect(within(list).getByText(passwordWarning)).toBeInTheDocument()
    expect(screen.queryByText('Current Configuration')).not.toBeInTheDocument()
  })

  it('renders every warning for a host in order', () => {
    renderTable([{ ...baseHost, domain_names: 'multi.example.com', warnings: [warningText, passwordWarning] }])

    const items = within(screen.getByRole('list', { name: 'Import warnings for multi.example.com' })).getAllByRole('listitem')
    expect(items.map((item) => item.textContent)).toEqual([warningText, passwordWarning])
  })

  it('keeps warnings tied to their own host row', () => {
    renderTable([
      { ...baseHost, domain_names: 'warned.example.com', warnings: [warningText] },
      { ...baseHost, domain_names: 'clean.example.com', warnings: [] },
    ])

    expect(screen.getByRole('list', { name: 'Import warnings for warned.example.com' })).toBeInTheDocument()
    expect(screen.queryByRole('list', { name: 'Import warnings for clean.example.com' })).not.toBeInTheDocument()
  })

  it('renders no warning list when warnings are absent, empty, or null', () => {
    renderTable([
      { ...baseHost, domain_names: 'absent.example.com' },
      { ...baseHost, domain_names: 'empty.example.com', warnings: [] },
      { ...baseHost, domain_names: 'null.example.com', warnings: null },
    ])

    expect(screen.queryByRole('list')).not.toBeInTheDocument()
    expect(screen.getByText('absent.example.com')).toBeInTheDocument()
    expect(screen.getByText('empty.example.com')).toBeInTheDocument()
    expect(screen.getByText('null.example.com')).toBeInTheDocument()
  })
})
