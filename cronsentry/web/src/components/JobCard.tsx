import { useState } from 'react';
import { formatTime, type Job } from '../types';

interface JobCardProps {
  job: Job;
  apiOrigin: string;
  onOpen: (id: string) => void;
  onDelete: (id: string) => Promise<string | null>;
}

export function pingCurl(apiOrigin: string, pingToken: string, suffix = '') {
  const root = apiOrigin.replace(/\/$/, '');
  const path = suffix ? `/${suffix}` : '';
  return `curl -X POST ${root}/api/ping/${pingToken}${path}`;
}

const statusColors: Record<string, string> = {
  healthy: 'bg-green-100 text-green-800',
  late: 'bg-yellow-100 text-yellow-800',
  missing: 'bg-red-100 text-red-800',
  paused: 'bg-gray-100 text-gray-800',
};

function CopyLine({ label, value, hint }: { label: string; value: string; hint?: string }) {
  const [copied, setCopied] = useState(false);

  return (
    <div>
      <p className="text-xs font-medium text-gray-500">{label}</p>
      {hint ? <p className="mt-1 text-xs text-gray-500">{hint}</p> : null}
      <div className="mt-2 flex items-center gap-2">
        <code className="block flex-1 overflow-x-auto rounded bg-gray-50 px-2 py-1 text-xs text-gray-800">{value}</code>
        <button
          type="button"
          onClick={async () => {
            try {
              await navigator.clipboard.writeText(value);
            } catch {
              const area = document.createElement('textarea');
              area.value = value;
              document.body.appendChild(area);
              area.select();
              document.execCommand('copy');
              area.remove();
            }
            setCopied(true);
            window.setTimeout(() => setCopied(false), 1500);
          }}
          className="shrink-0 rounded-md bg-gray-100 px-2 py-1 text-xs font-medium text-gray-700 hover:bg-gray-200"
        >
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
    </div>
  );
}

export function PingCommand({ apiOrigin, pingToken }: { apiOrigin: string; pingToken: string }) {
  return (
    <CopyLine
      label="Ping command"
      value={pingCurl(apiOrigin, pingToken)}
      hint="Treat this URL like a password. Do not commit it, paste it in chat, or put it in a screenshot. Anyone who has it can record a ping."
    />
  );
}

export function PingSignals({ apiOrigin, pingToken }: { apiOrigin: string; pingToken: string }) {
  return (
    <div className="mt-4 space-y-3">
      <CopyLine
        label="Start"
        value={pingCurl(apiOrigin, pingToken, 'start')}
        hint="Call when the job begins. A later success ping records how long it ran."
      />
      <CopyLine
        label="Fail"
        value={pingCurl(apiOrigin, pingToken, 'fail')}
        hint="Call on a non-zero exit. The job is marked missing immediately."
      />
      <p className="text-xs text-gray-500">
        Add <code className="rounded bg-gray-50 px-1">--data-binary @log.txt</code> to store output. OpenSentry keeps 64KB per ping and the 20 newest logs.
      </p>
    </div>
  );
}

export function JobCard({ job, apiOrigin, onOpen, onDelete }: JobCardProps) {
  const [deleteError, setDeleteError] = useState<string | null>(null);

  return (
    <div className="bg-white rounded-lg shadow p-6 hover:shadow-md transition-shadow">
      <div className="flex justify-between items-start gap-3">
        <div>
          <h3 className="text-lg font-semibold text-gray-900">{job.name}</h3>
          <p className="mt-1 text-sm text-gray-500">{job.description || 'No description'}</p>
        </div>
        <span className={`px-2.5 py-0.5 rounded-full text-xs font-medium ${statusColors[job.status] ?? statusColors.paused}`}>
          {job.status}
        </span>
      </div>

      <div className="mt-4 space-y-2">
        <div className="flex justify-between text-sm">
          <span className="text-gray-500">Schedule:</span>
          <span className="font-mono font-medium">{job.schedule} <span className="font-sans font-normal text-gray-500">{job.timezone || 'UTC'}</span></span>
        </div>
        <div className="flex justify-between text-sm">
          <span className="text-gray-500">Last Ping:</span>
          <span className="font-medium">{formatTime(job.last_ping)}</span>
        </div>
        <div className="flex justify-between text-sm">
          <span className="text-gray-500">Next Expected:</span>
          <span className="font-medium">{formatTime(job.next_expect)}</span>
        </div>
      </div>

      <div className="mt-4">
        <PingCommand apiOrigin={apiOrigin} pingToken={job.ping_token} />
      </div>

      {deleteError ? <p className="mt-3 text-sm text-red-600">{deleteError}</p> : null}

      <div className="mt-4 flex justify-end space-x-2">
        <button
          type="button"
          onClick={() => onOpen(job.id)}
          className="px-3 py-1 text-sm font-medium text-blue-600 hover:text-blue-800"
        >
          Details
        </button>
        <button
          type="button"
          onClick={async () => {
            setDeleteError(null);
            const message = await onDelete(job.id);
            if (message) setDeleteError(message);
          }}
          className="px-3 py-1 text-sm text-red-600 hover:text-red-800"
        >
          Delete
        </button>
      </div>
    </div>
  );
}
