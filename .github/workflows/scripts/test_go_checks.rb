# Run with ruby .github/workflows/scripts/test_go_checks.rb
require "yaml"
require "tmpdir"
require "open3"

def workflow(name)
  YAML.load_file(File.join(__dir__, "..", "#{name}.yml"))
end

%w[test pr-go-test-coverage].each do |name|
  config = workflow(name)
  events = config["on"] || config[true] # YAML 1.1 parses "on" as true
  %w[push pull_request].each do |event|
    abort "#{name} missing #{event} branch" unless events.fetch(event).fetch("branches").include?("20260106")
  end
end

steps = workflow("pr-checks-run").fetch("jobs").fetch("backend-checks").fetch("steps")
{"go-test" => ["✅ Passed", "⚠️ Failed"], "go-vet" => ["✅ Good", "⚠️ Issues found"]}.each do |id, expected|
  step = steps.find { |entry| entry["id"] == id }
  expected.each_with_index do |label, code|
    Dir.mktmpdir do |dir|
      # Drive the actual workflow pipeline, including tee, without invoking Go.
      script = "go() { echo simulated; return #{code}; }\n" + step.fetch("run")
      output, status = Open3.capture2e({"GITHUB_OUTPUT" => "result"}, "bash", "-e", "-c", script, chdir: dir)
      unless status.exitstatus == code && File.read(File.join(dir, "result")).strip == "status=#{label}"
        abort "#{id} reported incorrect result for exit #{code}: #{output}"
      end
      puts "#{id} exit #{code} -> #{label}"
    end
  end
end
