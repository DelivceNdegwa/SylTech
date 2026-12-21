# A second, smaller server for the Go rewrite: the whole stack must fit in 2 GB here before it moves to the
# main server (which is then resized down). Same image, key, network and firewall as the main server, so the
# same Ansible playbooks set it up. Remove it when done:  terraform apply -var test_server=false

variable "test_server" {
  type        = bool
  description = "Create the 2 GB test server for the Go rewrite."
  default     = false
}

variable "test_server_type" {
  type    = string
  default = "t3.small" # 2 vCPU (burstable), 2 GB
}

resource "aws_instance" "test" {
  count                  = var.test_server ? 1 : 0
  ami                    = data.aws_instance.syltech.ami
  instance_type          = var.test_server_type
  key_name               = data.aws_instance.syltech.key_name
  subnet_id              = data.aws_instance.syltech.subnet_id
  vpc_security_group_ids = data.aws_instance.syltech.vpc_security_group_ids

  root_block_device {
    volume_type           = "gp3"
    volume_size           = 20
    encrypted             = true
    delete_on_termination = true
  }

  metadata_options {
    http_tokens = "required" # IMDSv2 only
  }

  credit_specification {
    cpu_credits = "standard" # never bills for extra CPU; a busy spell just slows down
  }

  tags = { Name = "syltech-go-test" }

  lifecycle {
    ignore_changes = [ami] # a newer image elsewhere must not replace this server
  }
}

# Fixed IP so a test router's tunnel and the sslip.io name survive a stop/start.
resource "aws_eip" "test" {
  count    = var.test_server ? 1 : 0
  domain   = "vpc"
  instance = aws_instance.test[0].id
  tags     = { Name = "syltech-go-test" }
}

output "test_public_ip" {
  value = var.test_server ? aws_eip.test[0].public_ip : null
}

output "test_domain" {
  value = var.test_server ? "${replace(aws_eip.test[0].public_ip, ".", "-")}.sslip.io" : null
}
