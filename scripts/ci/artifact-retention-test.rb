#!/usr/bin/env ruby
# Every artifact upload states how long it is kept. Without retention-days the
# repository default applies (90 days), and the sandbox daemons alone filled
# tens of gigabytes of billed storage that way. An upload that is only handed
# from one job to a later one needs a day. No workflow step is executed.
# Refs: HSWE-17.240
require "yaml"

MAX_DAYS = 1
dir = ARGV[0] || File.expand_path("../../.github/workflows", __dir__)

errors = []
uploads = 0
Dir[File.join(dir, "*.{yml,yaml}")].sort.each do |path|
  YAML.load_file(path).fetch("jobs", {}).each do |job_name, job|
    job.fetch("steps", []).each do |step|
      next unless step.fetch("uses", "").start_with?("actions/upload-artifact@")

      uploads += 1
      days = step.dig("with", "retention-days")
      next if days.is_a?(Integer) && days.between?(1, MAX_DAYS)

      errors << "#{File.basename(path)}: job #{job_name}: upload of " \
                "#{step.dig('with', 'name').inspect} has retention-days #{days.inspect}, " \
                "want at most #{MAX_DAYS}"
    end
  end
end

# A check that finds nothing to look at has not passed.
errors << "no artifact upload found under #{dir}" if uploads.zero?
abort errors.join("\n") unless errors.empty?
puts "#{uploads} artifact uploads, each kept at most #{MAX_DAYS} day."
